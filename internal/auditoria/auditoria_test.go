package auditoria

import (
	"context"
	"testing"

	"bastiao/internal/store"
)

func TestCadeia(t *testing.T) {
	ctx := context.Background()
	db, err := store.Abrir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := Nova(db)
	for i := range 5 {
		if err := a.Registrar(ctx, Evento{Evento: "cifrar", De: "servico-a", Para: "servico-b", Operacao: "op", Resultado: "ok", IDPedido: string(rune('a' + i))}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := a.Verificar(ctx); err != nil || n != 5 {
		t.Fatalf("verificar: n=%d err=%v", n, err)
	}
	ult, _ := a.Ultimas(ctx, 2)
	if len(ult) != 2 || ult[1].Seq != 5 {
		t.Fatalf("últimas = %+v", ult)
	}

	// outra instância (reinício) continua a mesma cadeia
	b := Nova(db)
	b.Registrar(ctx, Evento{Evento: "admin", Resultado: "ok"})
	if n, err := b.Verificar(ctx); err != nil || n != 6 {
		t.Fatalf("depois de reiniciar: n=%d err=%v", n, err)
	}

	// adulterar uma linha quebra a cadeia
	db.ExecContext(ctx, `UPDATE auditoria SET resultado = 'ok-falso' WHERE seq = 3`)
	if _, err := a.Verificar(ctx); err == nil {
		t.Fatal("não percebeu linha alterada")
	}
	db.ExecContext(ctx, `UPDATE auditoria SET resultado = 'ok' WHERE seq = 3`)
	if _, err := a.Verificar(ctx); err != nil {
		t.Fatalf("restaurada: %v", err)
	}
	// apagar uma linha quebra a cadeia
	db.ExecContext(ctx, `DELETE FROM auditoria WHERE seq = 2`)
	if _, err := a.Verificar(ctx); err == nil {
		t.Fatal("não percebeu linha apagada")
	}
}
