package backup

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestIdaEVolta(t *testing.T) {
	c := Conteudo{Versao: 1, CriadoEm: time.Now().UTC(), Banco: []byte("banco"), Chaves: map[string][]byte{"atual.chave": []byte("k")}}
	senha := []byte("uma senha bem longa")
	dados, err := Cifrar(c, senha)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(dados, []byte("banco")) {
		t.Fatal("conteúdo em claro no backup")
	}
	lido, err := Decifrar(dados, senha)
	if err != nil || string(lido.Banco) != "banco" || string(lido.Chaves["atual.chave"]) != "k" {
		t.Fatalf("lido = %+v, err = %v", lido, err)
	}
	if _, err := Decifrar(dados, []byte("outra senha bem longa")); !errors.Is(err, ErrSenha) {
		t.Fatalf("senha errada: %v", err)
	}
	dados[len(dados)-1] ^= 1
	if _, err := Decifrar(dados, senha); !errors.Is(err, ErrSenha) {
		t.Fatalf("arquivo adulterado: %v", err)
	}
}

func TestSenhaCurtaERecusada(t *testing.T) {
	if _, err := Cifrar(Conteudo{Versao: 1}, []byte("curta")); err == nil {
		t.Fatal("aceitou senha curta")
	}
}

func TestNaoEBackup(t *testing.T) {
	if _, err := Decifrar([]byte("qualquer coisa"), []byte("uma senha bem longa")); err == nil {
		t.Fatal("aceitou arquivo qualquer")
	}
}
