package identidade

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGerarELer(t *testing.T) {
	pub, priv, err := Gerar()
	if err != nil {
		t.Fatal(err)
	}
	derivada, err := priv.Publica()
	if err != nil || derivada != pub {
		t.Fatalf("pública derivada não bate: %v", err)
	}
	lida, err := LerPublica(pub.String())
	if err != nil || lida != pub {
		t.Fatalf("ida e volta do texto falhou: %v", err)
	}
	if len(pub.Impressao()) != 16 {
		t.Fatalf("impressão %q", pub.Impressao())
	}
}

func TestPublicaRecusada(t *testing.T) {
	pub, _, _ := Gerar()
	texto := pub.String()
	for nome, s := range map[string]string{
		"sem prefixo":        strings.TrimPrefix(texto, "bastiao1:"),
		"prefixo errado":     "bastiao2:" + strings.TrimPrefix(texto, "bastiao1:"),
		"curta":              texto[:len(texto)-2],
		"longa":              texto + "AA",
		"base64 padrão":      strings.ReplaceAll(strings.ReplaceAll(texto, "-", "+"), "_", "/") + "=",
		"zerada":             Publica{}.String(),
		"vazia":              "",
		"caractere inválido": texto[:len(texto)-1] + "*",
	} {
		t.Run(nome, func(t *testing.T) {
			if _, err := LerPublica(s); err == nil {
				t.Fatalf("aceitou %q", s)
			}
		})
	}
}

func TestLerPublicas(t *testing.T) {
	a, _, _ := Gerar()
	b, _, _ := Gerar()
	lista, err := LerPublicas(a.String() + " , " + b.String() + ",")
	if err != nil || len(lista) != 2 || lista[0] != a || lista[1] != b {
		t.Fatalf("lista = %v, err = %v", lista, err)
	}
	if _, err := LerPublicas(" , "); err == nil {
		t.Fatal("aceitou lista vazia")
	}
}

func TestArquivoDaPrivada(t *testing.T) {
	dir := t.TempDir()
	caminho := filepath.Join(dir, "chave")
	pub, priv, _ := Gerar()
	if err := SalvarPrivada(caminho, &priv); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(caminho)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("permissão %o, quero 0600", info.Mode().Perm())
	}
	if err := SalvarPrivada(caminho, &priv); err == nil {
		t.Fatal("sobrescreveu chave existente")
	}
	lida, err := LerPrivada(caminho)
	if err != nil || lida != priv {
		t.Fatalf("leitura falhou: %v", err)
	}

	if err := os.Chmod(caminho, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LerPrivada(caminho); err == nil {
		t.Fatal("aceitou chave privada legível por outros")
	}
	os.Chmod(caminho, 0o600)

	p2, pub2, gerou, err := Garantir(caminho)
	if err != nil || gerou || p2 != priv || pub2 != pub {
		t.Fatalf("Garantir com arquivo existente: gerou=%v err=%v", gerou, err)
	}
	_, pub3, gerou, err := Garantir(filepath.Join(dir, "sub", "nova"))
	if err != nil || !gerou || pub3 == pub {
		t.Fatalf("Garantir sem arquivo: gerou=%v err=%v", gerou, err)
	}
}

func TestPrivadaMalformada(t *testing.T) {
	dir := t.TempDir()
	for nome, conteudo := range map[string]string{
		"pública no lugar": "bastiao1:AAAA",
		"lixo":             "qualquer coisa",
		"curta":            "bastiao1-privada:AAAA",
	} {
		t.Run(nome, func(t *testing.T) {
			c := filepath.Join(dir, strings.ReplaceAll(nome, " ", "_"))
			os.WriteFile(c, []byte(conteudo), 0o600)
			if _, err := LerPrivada(c); err == nil {
				t.Fatal("aceitou")
			}
		})
	}
}

func FuzzLerPublica(f *testing.F) {
	pub, _, _ := Gerar()
	f.Add(pub.String())
	f.Add("bastiao1:")
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		p, err := LerPublica(s)
		if err == nil {
			if again, err2 := LerPublica(p.String()); err2 != nil || again != p {
				t.Fatalf("aceitou %q mas não reproduz", s)
			}
		}
	})
}
