package config

import (
	"log/slog"
	"testing"
)

func ambiente(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestPadroes(t *testing.T) {
	c, err := Carregar(ambiente(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Escuta != PadraoEscuta || c.Dados != PadraoDados || c.Chaves != PadraoChaves || c.Socket != PadraoSocket {
		t.Fatalf("padrões errados: %+v", c)
	}
	if c.Log != slog.LevelInfo {
		t.Fatalf("log padrão = %v, quero info", c.Log)
	}
}

func TestValoresDoAmbiente(t *testing.T) {
	c, err := Carregar(ambiente(map[string]string{
		"BASTIAO_ESCUTA": "0.0.0.0:9000",
		"BASTIAO_DADOS":  "/var/dados",
		"BASTIAO_LOG":    " DEBUG ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Escuta != "0.0.0.0:9000" || c.Dados != "/var/dados" || c.Log != slog.LevelDebug {
		t.Fatalf("valores não lidos: %+v", c)
	}
}

func TestRecusados(t *testing.T) {
	casos := map[string]map[string]string{
		"escuta sem porta":      {"BASTIAO_ESCUTA": "localhost"},
		"porta zero":            {"BASTIAO_ESCUTA": ":0"},
		"porta grande":          {"BASTIAO_ESCUTA": ":70000"},
		"porta texto":           {"BASTIAO_ESCUTA": ":http"},
		"dados relativo":        {"BASTIAO_DADOS": "dados"},
		"chaves com ..":         {"BASTIAO_CHAVES": "/chaves/../etc"},
		"socket relativo":       {"BASTIAO_SOCKET": "admin.sock"},
		"log desconhecido":      {"BASTIAO_LOG": "verboso"},
		"dados com barra final": {"BASTIAO_DADOS": "/dados/"},
		"validade longa":        {"BASTIAO_VALIDADE": "10m"},
		"validade curta":        {"BASTIAO_VALIDADE": "1s"},
		"tolerância texto":      {"BASTIAO_TOLERANCIA": "muito"},
		"taxa zero":             {"BASTIAO_TAXA": "0"},
		"rajada negativa":       {"BASTIAO_RAJADA": "-5"},
	}
	for nome, amb := range casos {
		t.Run(nome, func(t *testing.T) {
			if _, err := Carregar(ambiente(amb)); err == nil {
				t.Fatalf("aceitou %v", amb)
			}
		})
	}
}
