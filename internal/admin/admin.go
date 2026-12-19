// Package admin é a administração do Bastião por socket unix. Não existe administração pela rede:
// o socket fica num tmpfs do próprio container (pasta 0700, socket 0600) e só é alcançável com
// `docker exec`. Cada conexão é conferida pelo uid do processo do outro lado (SO_PEERCRED).
//
// Protocolo: uma linha JSON de pedido {"comando":..., "args":[...]} e uma linha JSON de resposta
// {"ok":true,"dados":...} ou {"ok":false,"erro":"..."}.
package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"
)

// Manipulador executa um comando administrativo e devolve dados serializáveis em JSON.
type Manipulador func(ctx context.Context, args []string) (any, error)

const (
	limitePedido   = 64 << 10
	limiteResposta = 4 << 20
	prazoConexao   = 15 * time.Second
)

type pedido struct {
	Comando string   `json:"comando"`
	Args    []string `json:"args,omitempty"`
}

type resposta struct {
	OK    bool            `json:"ok"`
	Dados json.RawMessage `json:"dados,omitempty"`
	Erro  string          `json:"erro,omitempty"`
}

// Servidor atende o socket administrativo.
type Servidor struct {
	ln       *net.UnixListener
	comandos map[string]Manipulador
	log      *slog.Logger
	uid      uint32
	ctx      context.Context
	cancelar context.CancelFunc
	wg       sync.WaitGroup
}

// Escutar abre o socket em caminho e começa a atender. A pasta do socket precisa existir, ser do
// próprio processo e não ter permissão para grupo nem outros.
func Escutar(caminho string, comandos map[string]Manipulador, log *slog.Logger) (*Servidor, error) {
	if err := conferirPasta(filepath.Dir(caminho)); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(caminho); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s já existe e não é um socket", caminho)
		}
		if err := os.Remove(caminho); err != nil {
			return nil, fmt.Errorf("remover socket antigo: %w", err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: caminho, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("abrir socket administrativo: %w", err)
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(caminho, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("permissão do socket: %w", err)
	}

	ctx, cancelar := context.WithCancel(context.Background())
	s := &Servidor{
		ln:       ln,
		comandos: comandos,
		log:      log,
		uid:      uidProcesso(),
		ctx:      ctx,
		cancelar: cancelar,
	}
	s.wg.Add(1)
	go s.aceitar()
	return s, nil
}

// uidProcesso devolve o uid como uint32 (o tipo do kernel). No Linux os.Getuid nunca é negativo.
func uidProcesso() uint32 {
	return uint32(os.Getuid()) // #nosec G115 -- uid do Linux é uint32; Getuid só devolve -1 no Windows
}

func conferirPasta(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("pasta do socket: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("pasta do socket %s não é uma pasta", dir)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("pasta do socket %s com permissão %04o: precisa ser 0700", dir, perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uidProcesso() {
		return fmt.Errorf("pasta do socket %s pertence ao uid %d, não ao processo (%d)", dir, st.Uid, os.Getuid())
	}
	return nil
}

// Comandos devolve os nomes dos comandos registrados, em ordem.
func (s *Servidor) Comandos() []string {
	nomes := make([]string, 0, len(s.comandos))
	for n := range s.comandos {
		nomes = append(nomes, n)
	}
	sort.Strings(nomes)
	return nomes
}

// Fechar para de aceitar conexões, cancela os comandos em andamento e espera todos terminarem.
func (s *Servidor) Fechar() error {
	err := s.ln.Close()
	s.cancelar()
	s.wg.Wait()
	return err
}

func (s *Servidor) aceitar() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.log.Warn("admin: falha ao aceitar conexão", "erro", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.atender(conn)
		}()
	}
}

func (s *Servidor) atender(conn *net.UnixConn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(prazoConexao))

	uid, err := uidDoOutroLado(conn)
	if err != nil || uid != s.uid {
		s.log.Warn("admin: conexão recusada", "uid", uid, "erro", err)
		return
	}

	var p pedido
	dec := json.NewDecoder(io.LimitReader(conn, limitePedido))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		escrever(conn, resposta{Erro: "pedido inválido"})
		return
	}
	m, ok := s.comandos[p.Comando]
	if !ok {
		escrever(conn, resposta{Erro: fmt.Sprintf("comando desconhecido: %q", p.Comando)})
		return
	}

	ctx, cancelar := context.WithTimeout(s.ctx, prazoConexao)
	defer cancelar()
	dados, err := m(ctx, p.Args)
	if err != nil {
		s.log.Info("admin: comando falhou", "comando", p.Comando, "erro", err)
		escrever(conn, resposta{Erro: err.Error()})
		return
	}
	bruto, err := json.Marshal(dados)
	if err != nil {
		escrever(conn, resposta{Erro: "resposta não serializável"})
		return
	}
	s.log.Debug("admin: comando executado", "comando", p.Comando)
	escrever(conn, resposta{OK: true, Dados: bruto})
}

func escrever(w io.Writer, r resposta) {
	b, _ := json.Marshal(r)
	_, _ = w.Write(append(b, '\n'))
}

// uidDoOutroLado lê o uid do processo conectado (SO_PEERCRED), sem confiar no que ele diz.
func uidDoOutroLado(conn *net.UnixConn) (uint32, error) {
	bruto, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var errCred error
	if err := bruto.Control(func(fd uintptr) {
		cred, errCred = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if errCred != nil {
		return 0, errCred
	}
	return cred.Uid, nil
}

// Executar conecta no socket, envia um comando e devolve os dados da resposta.
func Executar(ctx context.Context, caminho, comando string, args []string) (json.RawMessage, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", caminho)
	if err != nil {
		return nil, fmt.Errorf("conectar ao Bastião: %w", err)
	}
	defer conn.Close()
	prazo := time.Now().Add(prazoConexao)
	if dl, ok := ctx.Deadline(); ok && dl.Before(prazo) {
		prazo = dl
	}
	_ = conn.SetDeadline(prazo)

	b, _ := json.Marshal(pedido{Comando: comando, Args: args})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, fmt.Errorf("enviar comando: %w", err)
	}
	linha, err := bufio.NewReader(io.LimitReader(conn, limiteResposta)).ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("ler resposta: %w", err)
	}
	var r resposta
	if err := json.Unmarshal(linha, &r); err != nil {
		return nil, fmt.Errorf("resposta inválida: %w", err)
	}
	if !r.OK {
		return nil, errors.New(r.Erro)
	}
	return r.Dados, nil
}
