// Package auditoria registra no SQLite cada decisão do Bastião, encadeada por hash: cada linha
// carrega o hash da anterior, então apagar ou alterar uma linha quebra a cadeia, e Verificar
// mostra onde. Nunca grava conteúdo de mensagem.
package auditoria

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"bastiao/internal/store"
)

// Evento é o que se registra.
type Evento struct {
	Evento    string `json:"evento"`
	De        string `json:"de,omitempty"`
	Para      string `json:"para,omitempty"`
	Operacao  string `json:"operacao,omitempty"`
	IDPedido  string `json:"id_pedido,omitempty"`
	Resultado string `json:"resultado"`
}

// Linha é um evento gravado.
type Linha struct {
	Seq int64  `json:"seq"`
	Em  string `json:"em"`
	Evento
}

// Auditoria grava em série (uma escrita por vez) para manter a cadeia.
type Auditoria struct {
	db       *sql.DB
	mu       sync.Mutex
	anterior []byte
	carregou bool
}

// Nova cria a auditoria sobre o banco.
func Nova(db *sql.DB) *Auditoria { return &Auditoria{db: db} }

var raiz = make([]byte, sha256.Size)

func hashLinha(anterior []byte, seq int64, em string, e Evento) []byte {
	h := sha256.New()
	h.Write(anterior)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(seq)) // #nosec G115 -- seq começa em 1 e só cresce
	h.Write(n[:])
	for _, campo := range []string{em, e.Evento, e.De, e.Para, e.Operacao, e.IDPedido, e.Resultado} {
		binary.BigEndian.PutUint64(n[:], uint64(len(campo))) // #nosec G115 -- len nunca é negativo
		h.Write(n[:])
		h.Write([]byte(campo))
	}
	return h.Sum(nil)
}

// Registrar grava o evento no fim da cadeia.
func (a *Auditoria) Registrar(ctx context.Context, e Evento) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.carregou {
		var ult []byte
		err := a.db.QueryRowContext(ctx, `SELECT hash FROM auditoria ORDER BY seq DESC LIMIT 1`).Scan(&ult)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			ult = raiz
		case err != nil:
			return err
		}
		a.anterior, a.carregou = ult, true
	}
	var seq int64
	if err := a.db.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM auditoria`).Scan(&seq); err != nil {
		return err
	}
	em := store.Formatar(time.Now())
	h := hashLinha(a.anterior, seq, em, e)
	if _, err := a.db.ExecContext(ctx, `INSERT INTO auditoria (seq, em, evento, de, para, operacao, id_pedido, resultado, hash_anterior, hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, seq, em, e.Evento, e.De, e.Para, e.Operacao, e.IDPedido, e.Resultado, a.anterior, h); err != nil {
		return err
	}
	a.anterior = h
	return nil
}

// Ultimas devolve as n linhas mais recentes, da mais antiga para a mais nova.
func (a *Auditoria) Ultimas(ctx context.Context, n int) ([]Linha, error) {
	if n <= 0 || n > 10_000 {
		n = 50
	}
	linhas, err := a.db.QueryContext(ctx, `SELECT seq, em, evento, coalesce(de,''), coalesce(para,''), coalesce(operacao,''), coalesce(id_pedido,''), resultado
		FROM (SELECT * FROM auditoria ORDER BY seq DESC LIMIT ?) ORDER BY seq`, n)
	if err != nil {
		return nil, err
	}
	defer linhas.Close()
	lista := []Linha{}
	for linhas.Next() {
		var l Linha
		if err := linhas.Scan(&l.Seq, &l.Em, &l.Evento.Evento, &l.De, &l.Para, &l.Operacao, &l.IDPedido, &l.Resultado); err != nil {
			return nil, err
		}
		lista = append(lista, l)
	}
	return lista, linhas.Err()
}

// Verificar refaz a cadeia inteira. Devolve quantas linhas conferiu, ou o erro na primeira quebra.
func (a *Auditoria) Verificar(ctx context.Context) (int, error) {
	linhas, err := a.db.QueryContext(ctx, `SELECT seq, em, evento, coalesce(de,''), coalesce(para,''), coalesce(operacao,''), coalesce(id_pedido,''), resultado, hash_anterior, hash
		FROM auditoria ORDER BY seq`)
	if err != nil {
		return 0, err
	}
	defer linhas.Close()
	anterior, esperado, n := raiz, int64(1), 0
	for linhas.Next() {
		var l Linha
		var hAnt, h []byte
		if err := linhas.Scan(&l.Seq, &l.Em, &l.Evento.Evento, &l.De, &l.Para, &l.Operacao, &l.IDPedido, &l.Resultado, &hAnt, &h); err != nil {
			return n, err
		}
		if l.Seq != esperado {
			return n, fmt.Errorf("cadeia quebrada: falta a linha %d (veio %d)", esperado, l.Seq)
		}
		if string(hAnt) != string(anterior) || string(hashLinha(anterior, l.Seq, l.Em, l.Evento)) != string(h) {
			return n, fmt.Errorf("cadeia quebrada na linha %d: conteúdo alterado", l.Seq)
		}
		anterior, esperado, n = h, esperado+1, n+1
	}
	return n, linhas.Err()
}
