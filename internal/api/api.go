// Package api é o servidor HTTP do Bastião na bastiao_net: duas rotas, POST /v1/cifrar e
// POST /v1/responder. Todo corpo é envelope. Respostas de erro são genéricas: o motivo vai só para
// a auditoria e o log.
package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"bastiao/internal/limite"
	"bastiao/internal/nucleo"
	"bastiao/pkg/envelope"
)

// LimiteCorpo é o maior corpo de requisição aceito.
const LimiteCorpo = envelope.LimiteEnvelope

// Nucleo é o que a API precisa do núcleo.
type Nucleo interface {
	Cifrar(ctx context.Context, dados []byte) ([]byte, error)
	Responder(ctx context.Context, dados []byte) ([]byte, error)
}

// NovoServidor monta o http.Server com timeouts e limites. Quem chama decide onde escutar.
func NovoServidor(n Nucleo, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           Handler(n, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// Handler devolve o roteador com as travas de borda aplicadas.
func Handler(n Nucleo, log *slog.Logger) http.Handler {
	porIP := limite.Novo(200, 400, 0)
	mux := http.NewServeMux()
	mux.Handle("POST /v1/cifrar", rota(n.Cifrar, porIP, log))
	mux.Handle("POST /v1/responder", rota(n.Responder, porIP, log))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { erro(w, http.StatusNotFound, "não encontrado") })
	return envoltorio(mux)
}

func envoltorio(prox http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, LimiteCorpo)
		prox.ServeHTTP(w, r)
	})
}

func rota(f func(context.Context, []byte) ([]byte, error), porIP *limite.Limitador, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !porIP.Permitir(ip, time.Now()) {
			erro(w, http.StatusTooManyRequests, "devagar")
			return
		}
		dados, err := io.ReadAll(r.Body)
		if err != nil {
			var grande *http.MaxBytesError
			if errors.As(err, &grande) {
				erro(w, http.StatusRequestEntityTooLarge, "grande demais")
				return
			}
			erro(w, http.StatusBadRequest, "pedido inválido")
			return
		}
		saida, err := f(r.Context(), dados)
		clear(dados)
		if err != nil {
			if rc := nucleo.ComoRecusa(err); rc != nil {
				log.Info("recusado", "rota", r.URL.Path, "ip", ip, "motivo", rc.Motivo)
				erro(w, rc.Status, mensagem(rc.Status))
				return
			}
			log.Error("erro interno", "rota", r.URL.Path, "erro", err)
			erro(w, http.StatusInternalServerError, "erro interno")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(saida)
	})
}

func mensagem(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "pedido inválido"
	case http.StatusRequestEntityTooLarge:
		return "grande demais"
	case http.StatusTooManyRequests:
		return "devagar"
	case http.StatusServiceUnavailable:
		return "ocupado"
	}
	return "recusado"
}

func erro(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"erro":"` + msg + `"}` + "\n"))
}
