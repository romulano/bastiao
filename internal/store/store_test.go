package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAbrirCriaPastaETabelas(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "dados")
	db, err := Abrir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("pasta de dados com permissão %o, quero 0700", info.Mode().Perm())
	}

	for _, tabela := range []string{"servicos", "chaves", "operacoes", "permissoes", "auditoria"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tabela).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("tabela %s não existe", tabela)
		}
	}
}

func TestMigrarDuasVezesNaoRepete(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Abrir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = Abrir(ctx, dir)
	if err != nil {
		t.Fatalf("segunda abertura: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migracao`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	lista, _ := listarMigracoes()
	if n != len(lista) {
		t.Fatalf("migrações registradas = %d, quero %d", n, len(lista))
	}
}

func TestRegrasDoBanco(t *testing.T) {
	ctx := context.Background()
	db, err := Abrir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `INSERT INTO servicos (nome, endereco, criado_em) VALUES ('servico-a', 'http://servico-a:8080', ?)`, Agora()); err != nil {
		t.Fatal(err)
	}

	recusados := map[string]string{
		"nome com maiúscula":           `INSERT INTO servicos (nome, endereco, criado_em) VALUES ('ServicoB', 'x', 'x')`,
		"nome com espaço":              `INSERT INTO servicos (nome, endereco, criado_em) VALUES ('servico b', 'x', 'x')`,
		"chave de tamanho errado":      `INSERT INTO chaves (servico, publica, valida_desde) VALUES ('servico-a', x'00', 'x')`,
		"chave de serviço inexistente": `INSERT INTO chaves (servico, publica, valida_desde) VALUES ('nao-existe', zeroblob(32), 'x')`,
		"permissão sem operação":       `INSERT INTO permissoes (origem, destino, operacao, concedida_em) VALUES ('servico-a', 'servico-a', 'nada', 'x')`,
	}
	for nome, sqlTexto := range recusados {
		t.Run(nome, func(t *testing.T) {
			if _, err := db.ExecContext(ctx, sqlTexto); err == nil {
				t.Fatal("o banco aceitou")
			}
		})
	}
}
