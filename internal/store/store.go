// Package store abre o SQLite do Bastião (WAL) e aplica as migrações embutidas no binário.
// O banco guarda só dados públicos: serviços, chaves públicas, operações, permissões e auditoria.
// Conteúdo de mensagem e pedidos pendentes nunca vêm para cá.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migracoes/*.sql
var migracoes embed.FS

// ArquivoBanco é o nome do arquivo SQLite dentro da pasta de dados.
const ArquivoBanco = "bastiao.db"

// Abrir garante a pasta de dados (0700), abre o banco e aplica as migrações pendentes.
func Abrir(ctx context.Context, dirDados string) (*sql.DB, error) {
	if err := os.MkdirAll(dirDados, 0o700); err != nil {
		return nil, fmt.Errorf("criar pasta de dados: %w", err)
	}
	dsn := "file:" + filepath.Join(dirDados, ArquivoBanco) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("abrir banco: %w", err)
	}
	db.SetMaxOpenConns(4)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("abrir banco: %w", err)
	}
	if err := Migrar(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

type migracao struct {
	versao int
	nome   string
}

func listarMigracoes() ([]migracao, error) {
	entradas, err := fs.ReadDir(migracoes, "migracoes")
	if err != nil {
		return nil, err
	}
	var lista []migracao
	for _, e := range entradas {
		nome := e.Name()
		prefixo, _, ok := strings.Cut(nome, "_")
		v, err := strconv.Atoi(prefixo)
		if !ok || err != nil || !strings.HasSuffix(nome, ".sql") {
			return nil, fmt.Errorf("migração com nome inválido: %s (esperado NNNN_nome.sql)", nome)
		}
		lista = append(lista, migracao{versao: v, nome: nome})
	}
	sort.Slice(lista, func(i, j int) bool { return lista[i].versao < lista[j].versao })
	for i := 1; i < len(lista); i++ {
		if lista[i].versao == lista[i-1].versao {
			return nil, fmt.Errorf("duas migrações com a versão %d", lista[i].versao)
		}
	}
	return lista, nil
}

// Migrar aplica, em ordem, cada migração ainda não aplicada, cada uma na sua transação.
func Migrar(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migracao (
		versao INTEGER PRIMARY KEY, nome TEXT NOT NULL, aplicada_em TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("criar controle de migrações: %w", err)
	}
	lista, err := listarMigracoes()
	if err != nil {
		return err
	}
	for _, m := range lista {
		if err := aplicar(ctx, db, m); err != nil {
			return fmt.Errorf("migração %s: %w", m.nome, err)
		}
	}
	return nil
}

func aplicar(ctx context.Context, db *sql.DB, m migracao) error {
	texto, err := migracoes.ReadFile("migracoes/" + m.nome)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM schema_migracao WHERE versao = ?`, m.versao).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, string(texto)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migracao (versao, nome, aplicada_em) VALUES (?, ?, ?)`,
		m.versao, m.nome, Agora()); err != nil {
		return err
	}
	return tx.Commit()
}

// Agora devolve o instante atual em UTC no formato gravado no banco.
func Agora() string { return Formatar(time.Now()) }

// Formatar converte um instante para o formato gravado no banco (RFC 3339, UTC).
func Formatar(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
