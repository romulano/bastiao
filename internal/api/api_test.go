package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bastiao/internal/nucleo"
)

type falso struct {
	err   error
	visto []byte
}

func (f *falso) Cifrar(_ context.Context, d []byte) ([]byte, error) {
	f.visto = append([]byte(nil), d...)
	if f.err != nil {
		return nil, f.err
	}
	return []byte(`{"ok":1}`), nil
}
func (f *falso) Responder(ctx context.Context, d []byte) ([]byte, error) { return f.Cifrar(ctx, d) }

func logMudo() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func servidor(t *testing.T, n Nucleo) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(Handler(n, logMudo()))
	t.Cleanup(s.Close)
	return s
}

func TestRotas(t *testing.T) {
	f := &falso{}
	s := servidor(t, f)
	for _, rota := range []string{"/v1/cifrar", "/v1/responder"} {
		resp, err := http.Post(s.URL+rota, "application/json", strings.NewReader("envelope"))
		if err != nil {
			t.Fatal(err)
		}
		corpo, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(corpo) != `{"ok":1}` || string(f.visto) != "envelope" {
			t.Fatalf("%s: %d %q", rota, resp.StatusCode, corpo)
		}
	}
}

func TestForaDasRotas(t *testing.T) {
	s := servidor(t, &falso{})
	for _, c := range []struct{ metodo, caminho string }{
		{"GET", "/v1/cifrar"}, {"GET", "/"}, {"POST", "/v1/outra"}, {"GET", "/.env"}, {"PUT", "/v1/responder"},
	} {
		req, _ := http.NewRequest(c.metodo, s.URL+c.caminho, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 && resp.StatusCode != 405 {
			t.Errorf("%s %s: %d", c.metodo, c.caminho, resp.StatusCode)
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: cabeçalhos de segurança faltando", c.metodo, c.caminho)
		}
	}
}

func TestRecusaGenerica(t *testing.T) {
	f := &falso{err: &nucleo.Recusa{Status: 403, Motivo: "sem permissão servico-a → servico-b → segredo"}}
	s := servidor(t, f)
	resp, _ := http.Post(s.URL+"/v1/cifrar", "", strings.NewReader("x"))
	corpo, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || strings.Contains(string(corpo), "servico") || strings.TrimSpace(string(corpo)) != `{"erro":"recusado"}` {
		t.Fatalf("recusa vazou motivo: %d %q", resp.StatusCode, corpo)
	}
	f.err = errors.New("detalhe interno do banco")
	resp, _ = http.Post(s.URL+"/v1/cifrar", "", strings.NewReader("x"))
	corpo, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 500 || strings.Contains(string(corpo), "banco") {
		t.Fatalf("erro interno vazou: %d %q", resp.StatusCode, corpo)
	}
}

func TestCorpoGrande(t *testing.T) {
	s := servidor(t, &falso{})
	resp, err := http.Post(s.URL+"/v1/cifrar", "", strings.NewReader(strings.Repeat("a", LimiteCorpo+1)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 413 {
		t.Fatalf("corpo grande: %d", resp.StatusCode)
	}
}

func TestServidorComTravas(t *testing.T) {
	s := NovoServidor(&falso{}, logMudo())
	if s.ReadHeaderTimeout == 0 || s.ReadTimeout == 0 || s.WriteTimeout == 0 || s.IdleTimeout == 0 {
		t.Fatal("timeout zerado deixa conexão lenta presa para sempre")
	}
	if s.MaxHeaderBytes == 0 || s.MaxHeaderBytes > 64<<10 {
		t.Fatalf("MaxHeaderBytes = %d", s.MaxHeaderBytes)
	}
}

// Limite por IP antes de qualquer autenticação: uma rajada de lixo vira 429 sem chegar ao núcleo.
func TestLimitePorIP(t *testing.T) {
	f := &falso{}
	s := servidor(t, f)
	vistos429 := 0
	for range 600 {
		resp, err := http.Post(s.URL+"/v1/cifrar", "application/json", strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		corpo, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			vistos429++
			if !strings.Contains(string(corpo), "devagar") {
				t.Fatalf("429 com corpo %q", corpo)
			}
		}
	}
	if vistos429 == 0 {
		t.Fatal("600 pedidos seguidos do mesmo IP e nenhum 429")
	}
}
