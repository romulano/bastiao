package registro

import (
	"context"
	"errors"
	"testing"
	"time"

	"bastiao/internal/store"
	"bastiao/pkg/identidade"
)

func novo(t *testing.T) (*Registro, context.Context) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Abrir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return Novo(db), ctx
}

func chave(t *testing.T) identidade.Publica {
	t.Helper()
	p, _, err := identidade.Gerar()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCadastroEChaves(t *testing.T) {
	r, ctx := novo(t)
	k1 := chave(t)
	if err := r.Cadastrar(ctx, "servico-a", "http://servico-a:8080/", k1); err != nil {
		t.Fatal(err)
	}
	if end, _ := r.Endereco(ctx, "servico-a"); end != "http://servico-a:8080" {
		t.Fatalf("endereço = %q", end)
	}
	if err := r.Cadastrar(ctx, "servico-a", "http://x:1", chave(t)); !errors.Is(err, ErrJaExiste) {
		t.Fatalf("cadastro duplicado: %v", err)
	}
	if err := r.Cadastrar(ctx, "servico-b", "http://x:1", k1); !errors.Is(err, ErrJaExiste) {
		t.Fatalf("mesma chave em dois serviços: %v", err)
	}

	k2 := chave(t)
	if err := r.AdicionarChave(ctx, "servico-a", k2); err != nil {
		t.Fatal(err)
	}
	ks, _ := r.Chaves(ctx, "servico-a")
	if len(ks) != 2 || ks[0] != k2 {
		t.Fatalf("chaves = %v (a mais nova primeiro)", ks)
	}
	if err := r.RevogarChave(ctx, "servico-a", k1.Impressao()); err != nil {
		t.Fatal(err)
	}
	if err := r.RevogarChave(ctx, "servico-a", k2.String()); !errors.Is(err, ErrInvalido) {
		t.Fatalf("revogou a única chave: %v", err)
	}
	if err := r.AdicionarChave(ctx, "servico-a", k1); !errors.Is(err, ErrJaExiste) {
		t.Fatalf("reusou chave revogada: %v", err)
	}
}

func TestNomesEEnderecos(t *testing.T) {
	r, ctx := novo(t)
	for _, nome := range []string{"bastiao", "A", "x", "com espaço", "-inicio"} {
		if err := r.Cadastrar(ctx, nome, "http://x:1", chave(t)); err == nil {
			t.Errorf("aceitou nome %q", nome)
		}
	}
	for _, end := range []string{"ftp://x", "x:1", "http://", "http://u:s@x:1", "http://x:1/?a=1", "http://x:1/#f", "http://x y:1"} {
		if err := r.Cadastrar(ctx, "servico-z", end, chave(t)); err == nil {
			t.Errorf("aceitou endereço %q", end)
		}
	}
}

func TestPermissoes(t *testing.T) {
	r, ctx := novo(t)
	r.Cadastrar(ctx, "servico-a", "http://a:1", chave(t))
	r.Cadastrar(ctx, "servico-b", "http://b:1", chave(t))

	if _, ok, _ := r.Permitido(ctx, "servico-a", "servico-b", "consultar"); ok {
		t.Fatal("permitido sem nada declarado")
	}
	if err := r.Conceder(ctx, "servico-a", "servico-b", "consultar"); !errors.Is(err, ErrNaoEncontrado) {
		t.Fatalf("concedeu operação fora do catálogo: %v", err)
	}
	if err := r.DeclararOperacao(ctx, "servico-b", "consultar", 2*time.Minute, 1000); err != nil {
		t.Fatal(err)
	}
	if err := r.Conceder(ctx, "servico-a", "servico-b", "consultar"); err != nil {
		t.Fatal(err)
	}
	regra, ok, err := r.Permitido(ctx, "servico-a", "servico-b", "consultar")
	if err != nil || !ok || regra.Janela != 2*time.Minute || regra.Limite != 1000 {
		t.Fatalf("regra = %+v ok=%v err=%v", regra, ok, err)
	}
	if _, ok, _ := r.Permitido(ctx, "servico-b", "servico-a", "consultar"); ok {
		t.Fatal("permissão vale no sentido inverso")
	}
	if err := r.Conceder(ctx, "servico-b", "servico-b", "consultar"); err == nil {
		t.Fatal("serviço pedindo a si mesmo")
	}

	// revogar o destino corta a permissão na hora
	r.RevogarServico(ctx, "servico-b")
	if _, ok, _ := r.Permitido(ctx, "servico-a", "servico-b", "consultar"); ok {
		t.Fatal("permitido com destino revogado")
	}
	if ks, _ := r.Chaves(ctx, "servico-b"); len(ks) != 0 {
		t.Fatal("serviço revogado ainda tem chave válida")
	}
}

func TestRemoverOperacaoLevaPermissoes(t *testing.T) {
	r, ctx := novo(t)
	r.Cadastrar(ctx, "servico-a", "http://a:1", chave(t))
	r.Cadastrar(ctx, "servico-b", "http://b:1", chave(t))
	r.DeclararOperacao(ctx, "servico-b", "op", time.Minute, 10)
	r.Conceder(ctx, "servico-a", "servico-b", "op")
	if err := r.RemoverOperacao(ctx, "servico-b", "op"); err != nil {
		t.Fatal(err)
	}
	if ps, _ := r.ListarPermissoes(ctx); len(ps) != 0 {
		t.Fatalf("sobrou permissão: %v", ps)
	}
	if err := r.DeclararOperacao(ctx, "servico-b", "op", 0, 10); err == nil {
		t.Fatal("aceitou janela zero")
	}
	if err := r.DeclararOperacao(ctx, "servico-b", "op", time.Minute, LimiteMaximo+1); err == nil {
		t.Fatal("aceitou limite acima do máximo")
	}
	if err := r.DeclararOperacao(ctx, "servico-b", "Op Inválida", time.Minute, 10); err == nil {
		t.Fatal("aceitou nome de operação inválido")
	}
}
