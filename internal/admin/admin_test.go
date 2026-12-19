package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pastaSegura(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func logMudo() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func subir(t *testing.T, comandos map[string]Manipulador) string {
	t.Helper()
	caminho := filepath.Join(pastaSegura(t), "admin.sock")
	s, err := Escutar(caminho, comandos, logMudo())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Fechar() })
	return caminho
}

func TestComandoIdaEVolta(t *testing.T) {
	caminho := subir(t, map[string]Manipulador{
		"eco": func(_ context.Context, args []string) (any, error) {
			return map[string]any{"args": args}, nil
		},
	})
	dados, err := Executar(context.Background(), caminho, "eco", []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	var r struct{ Args []string }
	if err := json.Unmarshal(dados, &r); err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Args, ",") != "a,b" {
		t.Fatalf("args = %v", r.Args)
	}
}

func TestErros(t *testing.T) {
	caminho := subir(t, map[string]Manipulador{
		"falha": func(context.Context, []string) (any, error) { return nil, errors.New("deu errado") },
	})
	if _, err := Executar(context.Background(), caminho, "nao-existe", nil); err == nil || !strings.Contains(err.Error(), "desconhecido") {
		t.Fatalf("comando desconhecido: err = %v", err)
	}
	if _, err := Executar(context.Background(), caminho, "falha", nil); err == nil || err.Error() != "deu errado" {
		t.Fatalf("erro do comando: err = %v", err)
	}
}

func TestPermissaoDoSocket(t *testing.T) {
	caminho := subir(t, map[string]Manipulador{})
	info, err := os.Stat(caminho)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket com permissão %o, quero 0600", info.Mode().Perm())
	}
}

func TestPastaAbertaRecusada(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "aberta")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Escutar(filepath.Join(dir, "admin.sock"), nil, logMudo()); err == nil {
		t.Fatal("aceitou pasta 0755")
	}
}

func TestArquivoNoLugarDoSocketRecusado(t *testing.T) {
	caminho := filepath.Join(pastaSegura(t), "admin.sock")
	if err := os.WriteFile(caminho, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Escutar(caminho, nil, logMudo()); err == nil {
		t.Fatal("apagou/aceitou um arquivo comum no lugar do socket")
	}
}

func TestSocketAntigoSubstituido(t *testing.T) {
	caminho := filepath.Join(pastaSegura(t), "admin.sock")
	velho, err := net.ListenUnix("unix", &net.UnixAddr{Name: caminho, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	velho.SetUnlinkOnClose(false)
	velho.Close()
	s, err := Escutar(caminho, map[string]Manipulador{}, logMudo())
	if err != nil {
		t.Fatalf("não substituiu socket antigo: %v", err)
	}
	s.Fechar()
}

func TestPedidoInvalido(t *testing.T) {
	caminho := subir(t, map[string]Manipulador{})
	for nome, bruto := range map[string]string{
		"json quebrado":  "{\n",
		"campo estranho": `{"comando":"x","extra":1}` + "\n",
		"pedido gigante": `{"comando":"` + strings.Repeat("a", limitePedido) + `"}` + "\n",
	} {
		t.Run(nome, func(t *testing.T) {
			conn, err := net.Dial("unix", caminho)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.Write([]byte(bruto)); err != nil {
				t.Fatal(err)
			}
			_ = conn.(*net.UnixConn).CloseWrite()
			resp, _ := io.ReadAll(conn)
			var r resposta
			if err := json.Unmarshal(resp, &r); err != nil {
				t.Fatalf("resposta ilegível: %q", resp)
			}
			if r.OK {
				t.Fatal("aceitou pedido inválido")
			}
		})
	}
}
