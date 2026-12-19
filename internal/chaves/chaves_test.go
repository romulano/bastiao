package chaves

import (
	"os"
	"path/filepath"
	"testing"
)

func pasta(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "chaves")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCarregarGeraUmaVez(t *testing.T) {
	d := pasta(t)
	c1, gerou, err := Carregar(d)
	if err != nil || !gerou {
		t.Fatalf("primeira carga: gerou=%v err=%v", gerou, err)
	}
	c2, gerou, err := Carregar(d)
	if err != nil || gerou || c2.Atual() != c1.Atual() {
		t.Fatalf("segunda carga gerou outra chave: gerou=%v err=%v", gerou, err)
	}
}

func TestPastaAbertaRecusada(t *testing.T) {
	d := pasta(t)
	os.Chmod(d, 0o755)
	if _, _, err := Carregar(d); err == nil {
		t.Fatal("aceitou pasta 0755")
	}
}

func TestTroca(t *testing.T) {
	d := pasta(t)
	c, _, _ := Carregar(d)
	velha := c.Atual()
	if err := c.Promover(); err == nil {
		t.Fatal("promoveu sem próxima")
	}
	pub, err := c.Preparar()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.ParaAbrir()) != 2 || c.Atual() != velha {
		t.Fatal("preparar mudou a atual ou não passou a abrir com a próxima")
	}
	if _, err := c.Preparar(); err == nil {
		t.Fatal("preparou duas vezes")
	}
	if err := c.Promover(); err != nil {
		t.Fatal(err)
	}
	nova := c.Atual()
	if p, _ := nova.Publica(); p != pub || len(c.ParaAbrir()) != 2 {
		t.Fatal("promover não trocou a atual ou perdeu a anterior")
	}
	// recarregar do disco mantém o estado
	r, _, err := Carregar(d)
	if err != nil || r.Atual() != nova || len(r.ParaAbrir()) != 2 {
		t.Fatalf("estado não persistiu: %v", err)
	}
	if err := c.Descartar(); err != nil {
		t.Fatal(err)
	}
	if len(c.ParaAbrir()) != 1 {
		t.Fatal("descartar não tirou a anterior")
	}
	if _, err := os.Stat(filepath.Join(d, "anterior.chave")); !os.IsNotExist(err) {
		t.Fatal("arquivo da anterior ficou")
	}
}
