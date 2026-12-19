// Package config lê a configuração do Bastião só por variáveis de ambiente. Nada fica fixo no
// código além dos padrões pensados para rodar dentro do container.
package config

import (
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config é a configuração do processo servidor.
type Config struct {
	Escuta     string        // BASTIAO_ESCUTA: endereço TCP da API na bastiao_net
	Dados      string        // BASTIAO_DADOS: pasta do SQLite
	Chaves     string        // BASTIAO_CHAVES: pasta das chaves privadas do Bastião
	Socket     string        // BASTIAO_SOCKET: socket unix da administração
	Log        slog.Level    // BASTIAO_LOG: debug, info, warn ou error
	Validade   time.Duration // BASTIAO_VALIDADE: validade do pacote (5s a 5m)
	Tolerancia time.Duration // BASTIAO_TOLERANCIA: tolerância de horário do envelope (5s a 5m)
	Taxa       float64       // BASTIAO_TAXA: pedidos por segundo por serviço
	Rajada     float64       // BASTIAO_RAJADA: pedidos de uma vez por serviço
}

// Padrões usados quando a variável não está definida.
const (
	PadraoEscuta     = ":8080"
	PadraoDados      = "/dados"
	PadraoChaves     = "/chaves"
	PadraoSocket     = "/run/bastiao/admin.sock"
	PadraoLog        = "info"
	PadraoValidade   = 60 * time.Second
	PadraoTolerancia = 30 * time.Second
	PadraoTaxa       = 50
	PadraoRajada     = 100
)

// Carregar monta a Config a partir de getenv (os.Getenv em produção) e valida cada valor.
func Carregar(getenv func(string) string) (Config, error) {
	ler := func(nome, padrao string) string {
		if v := strings.TrimSpace(getenv(nome)); v != "" {
			return v
		}
		return padrao
	}

	c := Config{
		Escuta: ler("BASTIAO_ESCUTA", PadraoEscuta),
		Dados:  ler("BASTIAO_DADOS", PadraoDados),
		Chaves: ler("BASTIAO_CHAVES", PadraoChaves),
		Socket: ler("BASTIAO_SOCKET", PadraoSocket),
	}

	if err := validarEscuta(c.Escuta); err != nil {
		return Config{}, err
	}
	for nome, caminho := range map[string]string{
		"BASTIAO_DADOS":  c.Dados,
		"BASTIAO_CHAVES": c.Chaves,
		"BASTIAO_SOCKET": c.Socket,
	} {
		if !filepath.IsAbs(caminho) || filepath.Clean(caminho) != caminho {
			return Config{}, fmt.Errorf("%s precisa ser um caminho absoluto e limpo: %q", nome, caminho)
		}
	}

	var err error
	if c.Log, err = lerNivel(ler("BASTIAO_LOG", PadraoLog)); err != nil {
		return Config{}, err
	}
	if c.Validade, err = lerDuracao("BASTIAO_VALIDADE", ler("BASTIAO_VALIDADE", PadraoValidade.String()), 5*time.Second, 5*time.Minute); err != nil {
		return Config{}, err
	}
	if c.Tolerancia, err = lerDuracao("BASTIAO_TOLERANCIA", ler("BASTIAO_TOLERANCIA", PadraoTolerancia.String()), 5*time.Second, 5*time.Minute); err != nil {
		return Config{}, err
	}
	if c.Taxa, err = lerNumero("BASTIAO_TAXA", ler("BASTIAO_TAXA", strconv.Itoa(PadraoTaxa)), 1, 100_000); err != nil {
		return Config{}, err
	}
	if c.Rajada, err = lerNumero("BASTIAO_RAJADA", ler("BASTIAO_RAJADA", strconv.Itoa(PadraoRajada)), 1, 100_000); err != nil {
		return Config{}, err
	}
	return c, nil
}

func validarEscuta(endereco string) error {
	_, porta, err := net.SplitHostPort(endereco)
	if err != nil {
		return fmt.Errorf("BASTIAO_ESCUTA inválido %q: %w", endereco, err)
	}
	n, err := strconv.Atoi(porta)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("BASTIAO_ESCUTA com porta inválida: %q", endereco)
	}
	return nil
}

func lerNivel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("BASTIAO_LOG inválido %q (use debug, info, warn ou error)", s)
}

func lerDuracao(nome, s string, minimo, maximo time.Duration) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || d < minimo || d > maximo {
		return 0, fmt.Errorf("%s inválido %q (de %s a %s)", nome, s, minimo, maximo)
	}
	return d, nil
}

func lerNumero(nome, s string, minimo, maximo float64) (float64, error) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n < minimo || n > maximo {
		return 0, fmt.Errorf("%s inválido %q (de %g a %g)", nome, s, minimo, maximo)
	}
	return n, nil
}
