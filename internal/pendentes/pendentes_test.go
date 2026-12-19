package pendentes

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func pedido(id string, agora time.Time) Pedido {
	return Pedido{ID: id, Origem: "servico-a", Destino: "servico-b", Operacao: "op", Emitido: agora, Prazo: agora.Add(time.Minute)}
}

func TestRespostaUnicaDoDestinoCerto(t *testing.T) {
	p := Novo(0)
	agora := time.Now()
	p.Registrar(pedido("1", agora), agora)
	if _, err := p.Responder("1", "servico-c", agora); !errors.Is(err, ErrOutroDestino) {
		t.Fatalf("outro serviço respondeu: %v", err)
	}
	if _, err := p.Responder("1", "servico-b", agora); err != nil {
		t.Fatalf("destino certo: %v", err)
	}
	if _, err := p.Responder("1", "servico-b", agora); !errors.Is(err, ErrNaoEncontrado) {
		t.Fatalf("segunda resposta: %v", err)
	}
	if _, err := p.Responder("nunca", "servico-b", agora); !errors.Is(err, ErrNaoEncontrado) {
		t.Fatalf("resposta sem pedido: %v", err)
	}
}

func TestJanela(t *testing.T) {
	p := Novo(0)
	agora := time.Now()
	p.Registrar(pedido("1", agora), agora)
	if _, err := p.Responder("1", "servico-b", agora.Add(time.Minute)); !errors.Is(err, ErrVencido) {
		t.Fatalf("resposta fora da janela: %v", err)
	}
	p.Registrar(pedido("2", agora), agora)
	if n := p.Varrer(agora.Add(2 * time.Minute)); n != 1 || p.Tamanho() != 0 {
		t.Fatalf("varredura: %d, sobrou %d", n, p.Tamanho())
	}
}

func TestUmaRespostaSobConcorrencia(t *testing.T) {
	p := Novo(0)
	agora := time.Now()
	p.Registrar(pedido("1", agora), agora)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 1000 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Responder("1", "servico-b", agora); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d respostas aceitas, quero 1", ok.Load())
	}
}

func TestCancelarETeto(t *testing.T) {
	p := Novo(3)
	agora := time.Now()
	for i := range 3 {
		if err := p.Registrar(pedido(fmt.Sprint(i), agora), agora); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Registrar(pedido("x", agora), agora); !errors.Is(err, ErrCapacidade) {
		t.Fatalf("teto: %v", err)
	}
	if n := p.CancelarServico("servico-b"); n != 3 {
		t.Fatalf("cancelou %d", n)
	}
}
