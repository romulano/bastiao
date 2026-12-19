// Package registro guarda no SQLite quem é quem (serviços e chaves públicas), o catálogo de
// operações de cada destino e a matriz de permissões. Tudo aqui é público; a consulta é feita a
// cada pedido, então revogar vale na hora.
package registro

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"bastiao/internal/store"
	"bastiao/pkg/envelope"
	"bastiao/pkg/identidade"
)

// Erros de negócio.
var (
	ErrNaoEncontrado = errors.New("não encontrado")
	ErrJaExiste      = errors.New("já existe")
	ErrInvalido      = errors.New("valor inválido")
)

// Padrões de operação: janela de resposta e tamanho máximo do conteúdo.
const (
	JanelaPadrao = 5 * time.Minute
	LimitePadrao = 1 << 20
	LimiteMaximo = 2 << 20
)

var padraoOperacao = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// Registro acessa o banco.
type Registro struct{ db *sql.DB }

// Novo cria o registro sobre um banco já migrado.
func Novo(db *sql.DB) *Registro { return &Registro{db: db} }

// Servico é a visão de um serviço cadastrado.
type Servico struct {
	Nome     string   `json:"nome"`
	Endereco string   `json:"endereco"`
	CriadoEm string   `json:"criado_em"`
	Revogado bool     `json:"revogado"`
	Chaves   []string `json:"chaves"`
}

// Operacao é um item do catálogo.
type Operacao struct {
	Destino string `json:"destino"`
	Nome    string `json:"nome"`
	Janela  string `json:"janela"`
	Limite  int    `json:"limite_bytes"`
}

// Permissao é uma linha da matriz.
type Permissao struct {
	Origem   string `json:"origem"`
	Destino  string `json:"destino"`
	Operacao string `json:"operacao"`
}

// Regra é o que o Bastião precisa saber para aceitar um pedido.
type Regra struct {
	Janela time.Duration
	Limite int
}

// ValidarEndereco aceita só URL http(s) com host, sem usuário, consulta nem fragmento.
func ValidarEndereco(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("%w: endereço %q (use http://nome:porta)", ErrInvalido, s)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func validarNome(nome string) error {
	if !envelope.NomeValido(nome) || nome == envelope.NomeBastiao {
		return fmt.Errorf("%w: nome de serviço %q (2 a 40 de a-z, 0-9 e hífen; 'bastiao' é reservado)", ErrInvalido, nome)
	}
	return nil
}

// ValidarOperacao confere o nome de uma operação.
func ValidarOperacao(nome string) error {
	if !padraoOperacao.MatchString(nome) {
		return fmt.Errorf("%w: operação %q (1 a 64 de a-z, 0-9, _ . -)", ErrInvalido, nome)
	}
	return nil
}

// Cadastrar cria um serviço com sua primeira chave pública.
func (r *Registro) Cadastrar(ctx context.Context, nome, endereco string, pub identidade.Publica) error {
	if err := validarNome(nome); err != nil {
		return err
	}
	end, err := ValidarEndereco(endereco)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	agora := store.Agora()
	if _, err := tx.ExecContext(ctx, `INSERT INTO servicos (nome, endereco, criado_em) VALUES (?, ?, ?)`, nome, end, agora); err != nil {
		if unico(err) {
			return fmt.Errorf("%w: serviço %s", ErrJaExiste, nome)
		}
		return err
	}
	if err := inserirChave(ctx, tx, nome, pub, agora); err != nil {
		return err
	}
	return tx.Commit()
}

func inserirChave(ctx context.Context, tx *sql.Tx, nome string, pub identidade.Publica, agora string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO chaves (servico, publica, valida_desde) VALUES (?, ?, ?)`, nome, pub[:], agora); err != nil {
		if unico(err) {
			return fmt.Errorf("%w: essa chave pública já foi usada (inclusive revogada)", ErrJaExiste)
		}
		return err
	}
	return nil
}

// AdicionarChave registra mais uma chave pública para um serviço (troca de chave).
func (r *Registro) AdicionarChave(ctx context.Context, nome string, pub identidade.Publica) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := exigirServicoAtivo(ctx, tx, nome); err != nil {
		return err
	}
	if err := inserirChave(ctx, tx, nome, pub, store.Agora()); err != nil {
		return err
	}
	return tx.Commit()
}

// RevogarChave revoga uma chave pelo texto público ou pela impressão. Não deixa o serviço sem chave.
func (r *Registro) RevogarChave(ctx context.Context, nome, chaveOuImpressao string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := exigirServicoAtivo(ctx, tx, nome); err != nil {
		return err
	}
	linhas, err := tx.QueryContext(ctx, `SELECT id, publica FROM chaves WHERE servico = ? AND revogada_em IS NULL`, nome)
	if err != nil {
		return err
	}
	alvo, total := int64(-1), 0
	for linhas.Next() {
		var id int64
		var b []byte
		if err := linhas.Scan(&id, &b); err != nil {
			_ = linhas.Close()
			return err
		}
		total++
		var p identidade.Publica
		copy(p[:], b)
		if p.String() == chaveOuImpressao || p.Impressao() == chaveOuImpressao {
			alvo = id
		}
	}
	if err := linhas.Err(); err != nil {
		_ = linhas.Close()
		return err
	}
	_ = linhas.Close()
	if alvo < 0 {
		return fmt.Errorf("%w: chave ativa %q no serviço %s", ErrNaoEncontrado, chaveOuImpressao, nome)
	}
	if total == 1 {
		return fmt.Errorf("%w: é a única chave ativa; adicione outra antes ou revogue o serviço", ErrInvalido)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chaves SET revogada_em = ? WHERE id = ?`, store.Agora(), alvo); err != nil {
		return err
	}
	return tx.Commit()
}

// RevogarServico desativa o serviço e todas as chaves dele.
func (r *Registro) RevogarServico(ctx context.Context, nome string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := exigirServicoAtivo(ctx, tx, nome); err != nil {
		return err
	}
	agora := store.Agora()
	if _, err := tx.ExecContext(ctx, `UPDATE servicos SET revogado_em = ? WHERE nome = ?`, agora, nome); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE chaves SET revogada_em = ? WHERE servico = ? AND revogada_em IS NULL`, agora, nome); err != nil {
		return err
	}
	return tx.Commit()
}

// MudarEndereco troca o endereço interno de um serviço.
func (r *Registro) MudarEndereco(ctx context.Context, nome, endereco string) error {
	end, err := ValidarEndereco(endereco)
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE servicos SET endereco = ? WHERE nome = ? AND revogado_em IS NULL`, end, nome)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: serviço ativo %s", ErrNaoEncontrado, nome)
	}
	return nil
}

func exigirServicoAtivo(ctx context.Context, tx *sql.Tx, nome string) error {
	var revogado sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT revogado_em FROM servicos WHERE nome = ?`, nome).Scan(&revogado)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && revogado.Valid) {
		return fmt.Errorf("%w: serviço ativo %s", ErrNaoEncontrado, nome)
	}
	return err
}

// Chaves devolve as chaves válidas de um serviço ativo, da mais nova para a mais antiga.
func (r *Registro) Chaves(ctx context.Context, nome string) ([]identidade.Publica, error) {
	linhas, err := r.db.QueryContext(ctx, `
		SELECT c.publica FROM chaves c JOIN servicos s ON s.nome = c.servico
		WHERE c.servico = ? AND c.revogada_em IS NULL AND s.revogado_em IS NULL
		ORDER BY c.valida_desde DESC, c.id DESC`, nome)
	if err != nil {
		return nil, err
	}
	defer linhas.Close()
	var lista []identidade.Publica
	for linhas.Next() {
		var b []byte
		if err := linhas.Scan(&b); err != nil {
			return nil, err
		}
		var p identidade.Publica
		copy(p[:], b)
		lista = append(lista, p)
	}
	return lista, linhas.Err()
}

// Endereco devolve o endereço de um serviço ativo.
func (r *Registro) Endereco(ctx context.Context, nome string) (string, error) {
	var end string
	err := r.db.QueryRowContext(ctx, `SELECT endereco FROM servicos WHERE nome = ? AND revogado_em IS NULL`, nome).Scan(&end)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNaoEncontrado
	}
	return end, err
}

// Listar devolve todos os serviços com as impressões das chaves ativas.
func (r *Registro) Listar(ctx context.Context) ([]Servico, error) {
	linhas, err := r.db.QueryContext(ctx, `SELECT nome, endereco, criado_em, revogado_em IS NOT NULL FROM servicos ORDER BY nome`)
	if err != nil {
		return nil, err
	}
	var lista []Servico
	for linhas.Next() {
		var s Servico
		if err := linhas.Scan(&s.Nome, &s.Endereco, &s.CriadoEm, &s.Revogado); err != nil {
			_ = linhas.Close()
			return nil, err
		}
		lista = append(lista, s)
	}
	if err := linhas.Err(); err != nil {
		_ = linhas.Close()
		return nil, err
	}
	_ = linhas.Close()
	for i := range lista {
		chaves, err := r.Chaves(ctx, lista[i].Nome)
		if err != nil {
			return nil, err
		}
		lista[i].Chaves = []string{}
		for _, c := range chaves {
			lista[i].Chaves = append(lista[i].Chaves, c.Impressao()+"  "+c.String())
		}
	}
	return lista, nil
}

// DeclararOperacao cria ou atualiza uma operação no catálogo de um destino.
func (r *Registro) DeclararOperacao(ctx context.Context, destino, nome string, janela time.Duration, limite int) error {
	if err := ValidarOperacao(nome); err != nil {
		return err
	}
	if janela < time.Second || janela > 24*time.Hour {
		return fmt.Errorf("%w: janela %s (de 1s a 24h)", ErrInvalido, janela)
	}
	if limite < 1 || limite > LimiteMaximo {
		return fmt.Errorf("%w: limite %d (de 1 a %d bytes)", ErrInvalido, limite, LimiteMaximo)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := exigirServicoAtivo(ctx, tx, destino); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO operacoes (destino, nome, janela_s, limite_bytes) VALUES (?, ?, ?, ?)
		ON CONFLICT (destino, nome) DO UPDATE SET janela_s = excluded.janela_s, limite_bytes = excluded.limite_bytes`,
		destino, nome, int(janela/time.Second), limite); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoverOperacao tira a operação do catálogo e as permissões que apontam para ela.
func (r *Registro) RemoverOperacao(ctx context.Context, destino, nome string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM permissoes WHERE destino = ? AND operacao = ?`, destino, nome); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM operacoes WHERE destino = ? AND nome = ?`, destino, nome)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: operação %s em %s", ErrNaoEncontrado, nome, destino)
	}
	return tx.Commit()
}

// ListarOperacoes devolve o catálogo inteiro.
func (r *Registro) ListarOperacoes(ctx context.Context) ([]Operacao, error) {
	linhas, err := r.db.QueryContext(ctx, `SELECT destino, nome, janela_s, limite_bytes FROM operacoes ORDER BY destino, nome`)
	if err != nil {
		return nil, err
	}
	defer linhas.Close()
	lista := []Operacao{}
	for linhas.Next() {
		var o Operacao
		var janela int
		if err := linhas.Scan(&o.Destino, &o.Nome, &janela, &o.Limite); err != nil {
			return nil, err
		}
		o.Janela = (time.Duration(janela) * time.Second).String()
		lista = append(lista, o)
	}
	return lista, linhas.Err()
}

// Conceder permite que origem peça a operação ao destino.
func (r *Registro) Conceder(ctx context.Context, origem, destino, operacao string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := exigirServicoAtivo(ctx, tx, origem); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM operacoes WHERE destino = ? AND nome = ?`, destino, operacao).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: operação %s não está no catálogo de %s (declare antes)", ErrNaoEncontrado, operacao, destino)
	}
	if origem == destino {
		return fmt.Errorf("%w: um serviço não pede a si mesmo", ErrInvalido)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO permissoes (origem, destino, operacao, concedida_em) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, origem, destino, operacao, store.Agora()); err != nil {
		return err
	}
	return tx.Commit()
}

// RevogarPermissao tira uma linha da matriz.
func (r *Registro) RevogarPermissao(ctx context.Context, origem, destino, operacao string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM permissoes WHERE origem = ? AND destino = ? AND operacao = ?`, origem, destino, operacao)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: permissão %s → %s → %s", ErrNaoEncontrado, origem, destino, operacao)
	}
	return nil
}

// ListarPermissoes devolve a matriz.
func (r *Registro) ListarPermissoes(ctx context.Context) ([]Permissao, error) {
	linhas, err := r.db.QueryContext(ctx, `SELECT origem, destino, operacao FROM permissoes ORDER BY origem, destino, operacao`)
	if err != nil {
		return nil, err
	}
	defer linhas.Close()
	lista := []Permissao{}
	for linhas.Next() {
		var p Permissao
		if err := linhas.Scan(&p.Origem, &p.Destino, &p.Operacao); err != nil {
			return nil, err
		}
		lista = append(lista, p)
	}
	return lista, linhas.Err()
}

// Permitido diz se origem pode pedir a operação ao destino, com as regras da operação. Os dois
// serviços precisam estar ativos. Negação por padrão: sem linha, sem permissão.
func (r *Registro) Permitido(ctx context.Context, origem, destino, operacao string) (Regra, bool, error) {
	var janela, limite int
	err := r.db.QueryRowContext(ctx, `
		SELECT o.janela_s, o.limite_bytes
		FROM permissoes p
		JOIN operacoes o ON o.destino = p.destino AND o.nome = p.operacao
		JOIN servicos so ON so.nome = p.origem AND so.revogado_em IS NULL
		JOIN servicos sd ON sd.nome = p.destino AND sd.revogado_em IS NULL
		WHERE p.origem = ? AND p.destino = ? AND p.operacao = ?`, origem, destino, operacao).Scan(&janela, &limite)
	if errors.Is(err, sql.ErrNoRows) {
		return Regra{}, false, nil
	}
	if err != nil {
		return Regra{}, false, err
	}
	return Regra{Janela: time.Duration(janela) * time.Second, Limite: limite}, true, nil
}

func unico(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
