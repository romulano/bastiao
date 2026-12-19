package limite

import (
	"testing"
	"time"
)

func TestRajadaEReposicao(t *testing.T) {
	l := Novo(10, 5, 0)
	agora := time.Now()
	for i := range 5 {
		if !l.Permitir("a", agora) {
			t.Fatalf("pedido %d da rajada recusado", i)
		}
	}
	if l.Permitir("a", agora) {
		t.Fatal("passou da rajada")
	}
	if !l.Permitir("b", agora) {
		t.Fatal("uma chave afetou outra")
	}
	if !l.Permitir("a", agora.Add(150*time.Millisecond)) {
		t.Fatal("não repôs fichas com o tempo")
	}
}

func TestTetoDeChaves(t *testing.T) {
	l := Novo(1, 1, 2)
	agora := time.Now()
	l.Permitir("a", agora)
	l.Permitir("b", agora)
	if l.Permitir("c", agora) {
		t.Fatal("passou do teto de chaves com baldes em uso")
	}
	if !l.Permitir("c", agora.Add(time.Minute)) {
		t.Fatal("não liberou baldes ociosos")
	}
}

func TestTemNaoGasta(t *testing.T) {
	l := Novo(1, 2, 0)
	agora := time.Unix(1000, 0)
	for range 10 {
		if !l.Tem("x", agora) {
			t.Fatal("chave nova sem ficha")
		}
	}
	l.Permitir("x", agora)
	l.Permitir("x", agora)
	if l.Tem("x", agora) {
		t.Fatal("balde vazio e Tem disse que tem")
	}
	if !l.Tem("x", agora.Add(time.Second)) {
		t.Fatal("depois de 1 s deveria ter reposto uma ficha")
	}
}
