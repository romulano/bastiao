package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bastiao/pkg/identidade"
)

func rodar(args []string, entrada string) (int, string, string) {
	var saida, erros bytes.Buffer
	c := executar(args, strings.NewReader(entrada), &saida, &erros)
	return c, saida.String(), erros.String()
}

func TestComandosDaLinha(t *testing.T) {
	if c, _, _ := rodar(nil, ""); c != 2 {
		t.Fatalf("sem comando: código %d, quero 2", c)
	}
	if c, _, e := rodar([]string{"inventado"}, ""); c != 2 || !strings.Contains(e, "desconhecido") {
		t.Fatalf("comando inventado: código %d, erros %q", c, e)
	}
	if c, s, _ := rodar([]string{"versao"}, ""); c != 0 || strings.TrimSpace(s) == "" {
		t.Fatalf("versao: código %d, saída %q", c, s)
	}
}

func TestAdminSemServidorFalha(t *testing.T) {
	t.Setenv("BASTIAO_SOCKET", t.TempDir()+"/nao-existe.sock")
	for _, cmd := range []string{"saude", "estado", "servico"} {
		if c, _, _ := rodar([]string{cmd}, ""); c != 1 {
			t.Fatalf("%s sem servidor: código %d, quero 1", cmd, c)
		}
	}
}

func TestGerarChave(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "sub", "chave")
	c, s, e := rodar([]string{"gerar-chave", "--saida", caminho}, "")
	if c != 0 {
		t.Fatalf("código %d: %s", c, e)
	}
	pub, err := identidade.LerPublica(strings.TrimSpace(s))
	if err != nil {
		t.Fatalf("pública impressa inválida: %v", err)
	}
	priv, err := identidade.LerPrivada(caminho)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := priv.Publica(); p != pub {
		t.Fatal("pública impressa não é a da chave gravada")
	}
	if c, _, _ := rodar([]string{"gerar-chave", "--saida", caminho}, ""); c == 0 {
		t.Fatal("sobrescreveu chave existente")
	}
	if c, _, _ := rodar([]string{"gerar-chave"}, ""); c != 2 {
		t.Fatal("aceitou sem --saida")
	}
	os.Remove(caminho)
}
