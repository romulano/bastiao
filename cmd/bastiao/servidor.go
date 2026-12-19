package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"bastiao/internal/admin"
	"bastiao/internal/api"
	"bastiao/internal/auditoria"
	"bastiao/internal/backup"
	"bastiao/internal/chaves"
	"bastiao/internal/config"
	"bastiao/internal/nucleo"
	"bastiao/internal/registro"
	"bastiao/internal/store"
	"bastiao/internal/versao"
	"bastiao/pkg/envelope"
	"bastiao/pkg/identidade"
)

func servir(erros io.Writer) int {
	cfg, err := config.Carregar(os.Getenv)
	if err != nil {
		fmt.Fprintln(erros, err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.Log}))

	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer parar()

	db, err := store.Abrir(ctx, cfg.Dados)
	if err != nil {
		log.Error("banco", "erro", err)
		return 1
	}
	defer db.Close()

	ch, gerou, err := chaves.Carregar(cfg.Chaves)
	if err != nil {
		log.Error("chaves do Bastião", "erro", err)
		return 1
	}
	if gerou {
		log.Info("chave do Bastião gerada agora; configure esta pública nos serviços", "publica", ch.Publicas()["atual"])
	}

	reg, aud := registro.Novo(db), auditoria.Nova(db)
	nuc := nucleo.Novo(reg, ch, aud, log, nucleo.Opcoes{
		Validade: cfg.Validade, Tolerancia: cfg.Tolerancia, Taxa: cfg.Taxa, Rajada: cfg.Rajada,
	})
	adm := &administracao{db: db, reg: reg, aud: aud, ch: ch, nuc: nuc, cfg: cfg, inicio: time.Now().UTC()}
	sock, err := admin.Escutar(cfg.Socket, adm.comandos(), log)
	if err != nil {
		log.Error("socket administrativo", "erro", err)
		return 1
	}
	defer sock.Fechar()

	ln, err := net.Listen("tcp", cfg.Escuta)
	if err != nil {
		log.Error("escutar", "endereco", cfg.Escuta, "erro", err)
		return 1
	}
	srv := api.NovoServidor(nuc, log)
	falhou := make(chan error, 1)
	go func() { falhou <- srv.Serve(ln) }()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				nuc.Varrer()
			}
		}
	}()
	log.Info("bastião no ar", "versao", versao.Versao, "escuta", cfg.Escuta, "publica", ch.Publicas()["atual"])

	codigo := 0
	select {
	case <-ctx.Done():
		log.Info("encerrando")
	case err := <-falhou:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("servidor parou", "erro", err)
			codigo = 1
		}
	}
	desligar, cancelar := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelar()
	if err := srv.Shutdown(desligar); err != nil {
		log.Warn("desligamento", "erro", err)
	}
	return codigo
}

// administracao reúne os comandos do socket administrativo.
type administracao struct {
	db     *sql.DB
	reg    *registro.Registro
	aud    *auditoria.Auditoria
	ch     *chaves.Chaves
	nuc    *nucleo.Nucleo
	cfg    config.Config
	inicio time.Time
}

type erroUso string

func (e erroUso) Error() string { return "uso: bastiao " + string(e) }

func (a *administracao) comandos() map[string]admin.Manipulador {
	return map[string]admin.Manipulador{
		"saude":     a.saude,
		"estado":    a.estado,
		"chave":     a.auditado("chave", a.chave),
		"servico":   a.auditado("servico", a.servico),
		"operacao":  a.auditado("operacao", a.operacao),
		"permissao": a.auditado("permissao", a.permissao),
		"auditoria": a.auditoria,
		"backup":    a.auditado("backup", a.backup),
	}
}

// auditado registra na auditoria cada comando que muda algo (as listagens também, sem custo).
func (a *administracao) auditado(grupo string, m admin.Manipulador) admin.Manipulador {
	return func(ctx context.Context, args []string) (any, error) {
		res, err := m(ctx, args)
		sub := ""
		if len(args) > 0 {
			sub = "." + args[0]
		}
		if sub == ".listar" || sub == ".publica" {
			return res, err
		}
		ev := auditoria.Evento{Evento: "admin." + grupo + sub, De: "admin", Resultado: "ok"}
		if len(args) > 1 && grupo != "backup" {
			ev.Para = args[1]
		}
		if err != nil {
			ev.Resultado = "erro: " + err.Error()
		}
		if e := a.aud.Registrar(ctx, ev); e != nil && err == nil {
			return nil, fmt.Errorf("auditoria: %w", e)
		}
		return res, err
	}
}

func (a *administracao) saude(ctx context.Context, _ []string) (any, error) {
	if err := a.db.PingContext(ctx); err != nil {
		return nil, errors.New("banco indisponível")
	}
	return map[string]string{"estado": "ok"}, nil
}

func (a *administracao) estado(ctx context.Context, _ []string) (any, error) {
	banco := "ok"
	if err := a.db.PingContext(ctx); err != nil {
		banco = "indisponível"
	}
	modoSocket := "?"
	if info, err := os.Stat(a.cfg.Socket); err == nil {
		modoSocket = fmt.Sprintf("%04o", info.Mode().Perm())
	}
	var servicos, operacoes, permissoes int
	for _, c := range []struct {
		sql  string
		dest *int
	}{
		{`SELECT count(*) FROM servicos WHERE revogado_em IS NULL`, &servicos},
		{`SELECT count(*) FROM operacoes`, &operacoes},
		{`SELECT count(*) FROM permissoes`, &permissoes},
	} {
		if err := a.db.QueryRowContext(ctx, c.sql).Scan(c.dest); err != nil {
			return nil, fmt.Errorf("contar: %w", err)
		}
	}
	return map[string]any{
		"versao":             versao.Versao,
		"iniciado_em":        a.inicio.Format(time.RFC3339),
		"escuta":             a.cfg.Escuta,
		"banco":              banco,
		"socket":             a.cfg.Socket,
		"socket_modo":        modoSocket,
		"uid":                os.Getuid(),
		"chaves_do_bastiao":  a.ch.Publicas(),
		"servicos_ativos":    servicos,
		"operacoes":          operacoes,
		"permissoes":         permissoes,
		"pedidos_pendentes":  a.nuc.Pendentes().Tamanho(),
		"validade_pacote":    a.cfg.Validade.String(),
		"tolerancia_horario": a.cfg.Tolerancia.String(),
	}, nil
}

func (a *administracao) chave(_ context.Context, args []string) (any, error) {
	uso := erroUso("chave publica|preparar|promover|descartar")
	if len(args) != 1 {
		return nil, uso
	}
	switch args[0] {
	case "publica":
		return a.ch.Publicas(), nil
	case "preparar":
		pub, err := a.ch.Preparar()
		if err != nil {
			return nil, err
		}
		return map[string]string{
			"proxima": pub.String(),
			"agora":   "configure BASTIAO_CHAVE_PUBLICA nos serviços com as duas (atual,proxima), reinicie-os e rode 'chave promover'",
		}, nil
	case "promover":
		if err := a.ch.Promover(); err != nil {
			return nil, err
		}
		return map[string]any{
			"chaves": a.ch.Publicas(),
			"agora":  "deixe só a nova em BASTIAO_CHAVE_PUBLICA nos serviços, reinicie-os e rode 'chave descartar'",
		}, nil
	case "descartar":
		if err := a.ch.Descartar(); err != nil {
			return nil, err
		}
		return a.ch.Publicas(), nil
	}
	return nil, uso
}

func (a *administracao) servico(ctx context.Context, args []string) (any, error) {
	uso := erroUso("servico cadastrar|listar|chave-adicionar|chave-revogar|endereco|revogar")
	if len(args) == 0 {
		return nil, uso
	}
	switch args[0] {
	case "listar":
		return a.reg.Listar(ctx)
	case "cadastrar":
		if len(args) < 2 {
			return nil, erroUso("servico cadastrar <nome> --chave <pública> --endereco <http://nome:porta>")
		}
		fs := novoFlagSet()
		chave := fs.String("chave", "", "")
		end := fs.String("endereco", "", "")
		if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 || *chave == "" || *end == "" {
			return nil, erroUso("servico cadastrar <nome> --chave <pública> --endereco <http://nome:porta>")
		}
		pub, err := identidade.LerPublica(*chave)
		if err != nil {
			return nil, err
		}
		if err := a.reg.Cadastrar(ctx, args[1], *end, pub); err != nil {
			return nil, err
		}
		return fmt.Sprintf("serviço %s cadastrado (chave %s)", args[1], pub.Impressao()), nil
	case "chave-adicionar":
		if len(args) != 3 {
			return nil, erroUso("servico chave-adicionar <nome> <pública>")
		}
		pub, err := identidade.LerPublica(args[2])
		if err != nil {
			return nil, err
		}
		if err := a.reg.AdicionarChave(ctx, args[1], pub); err != nil {
			return nil, err
		}
		return fmt.Sprintf("chave %s adicionada a %s (passa a ser usada para selar pacotes para ele)", pub.Impressao(), args[1]), nil
	case "chave-revogar":
		if len(args) != 3 {
			return nil, erroUso("servico chave-revogar <nome> <pública ou impressão>")
		}
		if err := a.reg.RevogarChave(ctx, args[1], args[2]); err != nil {
			return nil, err
		}
		return "chave revogada", nil
	case "endereco":
		if len(args) != 3 {
			return nil, erroUso("servico endereco <nome> <http://nome:porta>")
		}
		if err := a.reg.MudarEndereco(ctx, args[1], args[2]); err != nil {
			return nil, err
		}
		return "endereço atualizado", nil
	case "revogar":
		if len(args) != 2 {
			return nil, erroUso("servico revogar <nome>")
		}
		if err := a.reg.RevogarServico(ctx, args[1]); err != nil {
			return nil, err
		}
		n := a.nuc.Pendentes().CancelarServico(args[1])
		return fmt.Sprintf("serviço %s revogado; %d pedido(s) pendente(s) cancelado(s)", args[1], n), nil
	}
	return nil, uso
}

func (a *administracao) operacao(ctx context.Context, args []string) (any, error) {
	uso := erroUso("operacao declarar|remover|listar")
	if len(args) == 0 {
		return nil, uso
	}
	switch args[0] {
	case "listar":
		return a.reg.ListarOperacoes(ctx)
	case "declarar":
		usoD := erroUso("operacao declarar <destino> <operação> [--janela 5m] [--limite 1048576]")
		if len(args) < 3 {
			return nil, usoD
		}
		fs := novoFlagSet()
		janela := fs.Duration("janela", registro.JanelaPadrao, "")
		limite := fs.Int("limite", registro.LimitePadrao, "")
		if err := fs.Parse(args[3:]); err != nil || fs.NArg() != 0 {
			return nil, usoD
		}
		if err := a.reg.DeclararOperacao(ctx, args[1], args[2], *janela, *limite); err != nil {
			return nil, err
		}
		return fmt.Sprintf("operação %s declarada em %s (janela %s, limite %d bytes)", args[2], args[1], *janela, *limite), nil
	case "remover":
		if len(args) != 3 {
			return nil, erroUso("operacao remover <destino> <operação>")
		}
		if err := a.reg.RemoverOperacao(ctx, args[1], args[2]); err != nil {
			return nil, err
		}
		return "operação removida (e as permissões dela)", nil
	}
	return nil, uso
}

func (a *administracao) permissao(ctx context.Context, args []string) (any, error) {
	uso := erroUso("permissao conceder|revogar <origem> <destino> <operação> | permissao listar")
	if len(args) == 1 && args[0] == "listar" {
		return a.reg.ListarPermissoes(ctx)
	}
	if len(args) != 4 {
		return nil, uso
	}
	switch args[0] {
	case "conceder":
		if err := a.reg.Conceder(ctx, args[1], args[2], args[3]); err != nil {
			return nil, err
		}
		return fmt.Sprintf("%s pode pedir %s a %s", args[1], args[3], args[2]), nil
	case "revogar":
		if err := a.reg.RevogarPermissao(ctx, args[1], args[2], args[3]); err != nil {
			return nil, err
		}
		return "permissão revogada", nil
	}
	return nil, uso
}

func (a *administracao) auditoria(ctx context.Context, args []string) (any, error) {
	switch {
	case len(args) == 0:
		return a.aud.Ultimas(ctx, 50)
	case len(args) == 2 && args[0] == "ultimas":
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return nil, erroUso("auditoria ultimas <n>")
		}
		return a.aud.Ultimas(ctx, n)
	case len(args) == 1 && args[0] == "verificar":
		n, err := a.aud.Verificar(ctx)
		if err != nil {
			return nil, err
		}
		return fmt.Sprintf("auditoria íntegra: %d linha(s) conferida(s)", n), nil
	}
	return nil, erroUso("auditoria [ultimas <n>] | auditoria verificar")
}

func (a *administracao) backup(ctx context.Context, args []string) (any, error) {
	if len(args) != 1 {
		return nil, erroUso("backup (senha na entrada padrão)")
	}
	senha := []byte(args[0])
	defer clear(senha)
	if err := backup.ConferirSenha(senha); err != nil {
		return nil, err
	}
	tmp := filepath.Join(a.cfg.Dados, ".backup-"+envelope.NovoID()+".db")
	defer os.Remove(tmp)
	if _, err := a.db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return nil, fmt.Errorf("copiar banco: %w", err)
	}
	banco, err := os.ReadFile(tmp) // #nosec G304 -- caminho gerado aqui, dentro da pasta de dados
	if err != nil {
		return nil, err
	}
	arqs, err := a.ch.Arquivos()
	if err != nil {
		return nil, err
	}
	dados, err := backup.Cifrar(backup.Conteudo{Versao: 1, CriadoEm: time.Now().UTC(), Banco: banco, Chaves: arqs}, senha)
	for _, b := range arqs {
		clear(b)
	}
	if err != nil {
		return nil, err
	}
	return map[string]string{"arquivo": base64.StdEncoding.EncodeToString(dados)}, nil
}

func novoFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("bastiao", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}
