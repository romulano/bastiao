// Comando exemplo: serviço de demonstração que usa o SDK (pkg/cliente). Serve para o teste de
// ponta a ponta e como modelo de integração.
//
//	exemplo servir                         atende /bastiao/v1/receber (operações: eco, maiusculas, quem, falhar)
//	exemplo chave-publica                  imprime a pública deste serviço (para cadastrar no Bastião)
//	exemplo pedir <destino> <op> <texto>   pede uma operação a outro serviço pelo Bastião
//
// Configuração por ambiente: EXEMPLO_NOME, EXEMPLO_ESCUTA (:8080), BASTIAO_URL,
// BASTIAO_CHAVE_PUBLICA, BASTIAO_CHAVE_PRIVADA (/dados/chave).
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"bastiao/pkg/cliente"
	"bastiao/pkg/identidade"
)

func main() {
	os.Exit(executar(os.Args[1:]))
}

func env(nome, padrao string) string {
	if v := os.Getenv(nome); v != "" {
		return v
	}
	return padrao
}

func chavePrivada() string { return env("BASTIAO_CHAVE_PRIVADA", "/dados/chave") }

func novoCliente(gerar bool) (*cliente.Cliente, error) {
	return cliente.Novo(cliente.Config{
		Nome:         env("EXEMPLO_NOME", ""),
		URL:          env("BASTIAO_URL", "http://bastiao:8080"),
		ChavePrivada: chavePrivada(),
		ChaveBastiao: env("BASTIAO_CHAVE_PUBLICA", ""),
		GerarChave:   gerar,
	})
}

func executar(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "uso: exemplo servir | chave-publica | pedir <destino> <operação> <texto>")
		return 2
	}
	switch args[0] {
	case "servir":
		return servir()
	case "chave-publica":
		priv, err := identidade.LerPrivada(chavePrivada())
		if err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			return 1
		}
		pub, err := priv.Publica()
		priv.Zerar()
		if err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			return 1
		}
		fmt.Println(pub.String())
		return 0
	case "pedir":
		if len(args) != 4 {
			fmt.Fprintln(os.Stderr, "uso: exemplo pedir <destino> <operação> <texto>")
			return 2
		}
		c, err := novoCliente(false)
		if err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			return 1
		}
		ctx, cancelar := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelar()
		resp, err := c.Pedir(ctx, args[1], args[2], []byte(args[3]))
		if err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			return 1
		}
		fmt.Println(string(resp))
		return 0
	}
	fmt.Fprintf(os.Stderr, "comando desconhecido: %q\n", args[0])
	return 2
}

func servir() int {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	c, err := novoCliente(true)
	if err != nil {
		log.Error("cliente", "erro", err)
		return 1
	}
	log.Info("serviço de exemplo no ar", "nome", c.Nome(), "publica", c.Publica().String())

	ops := map[string]cliente.Operacao{
		"eco":        func(_ context.Context, _ string, b []byte) ([]byte, error) { return b, nil },
		"maiusculas": func(_ context.Context, _ string, b []byte) ([]byte, error) { return bytes.ToUpper(b), nil },
		"quem":       func(_ context.Context, origem string, _ []byte) ([]byte, error) { return []byte(origem), nil },
		"falhar": func(context.Context, string, []byte) ([]byte, error) {
			return nil, &cliente.Erro{Mensagem: "falha pedida pelo exemplo"}
		},
	}
	mux := http.NewServeMux()
	mux.Handle(cliente.RotaReceber, c.Atender(ops))
	srv := &http.Server{
		Addr: env("EXEMPLO_ESCUTA", ":8080"), Handler: mux,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer parar()
	falhou := make(chan error, 1)
	go func() { falhou <- srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-falhou:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("servidor", "erro", err)
			return 1
		}
	}
	desligar, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelar()
	_ = srv.Shutdown(desligar)
	return 0
}
