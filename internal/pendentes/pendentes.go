// Package pendentes guarda em memória os pedidos que o Bastião cifrou e que ainda esperam
// resposta. Uma resposta só é aceita para um pedido pendente, vinda do destino certo, uma vez e
// dentro da janela. Nada daqui vai para disco.
package pendentes

import (
	"errors"
	"sync"
	"time"
)

// Erros.
var (
	ErrNaoEncontrado = errors.New("pedido não está pendente")
	ErrOutroDestino  = errors.New("quem responde não é o destino do pedido")
	ErrVencido       = errors.New("janela de resposta passou")
	ErrCapacidade    = errors.New("pedidos pendentes demais")
)

// Pedido é o que o Bastião lembra de um pedido cifrado.
type Pedido struct {
	ID       string
	Origem   string
	Destino  string
	Operacao string
	Emitido  time.Time
	Prazo    time.Time
	Limite   int
}

// Pendentes é a memória de pedidos.
type Pendentes struct {
	mu  sync.Mutex
	m   map[string]Pedido
	max int
}

// Novo cria a memória com teto de tamanho (padrão 100.000).
func Novo(max int) *Pendentes {
	if max <= 0 {
		max = 100_000
	}
	return &Pendentes{m: make(map[string]Pedido), max: max}
}

// Registrar guarda um pedido novo.
func (p *Pendentes) Registrar(ped Pedido, agora time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.m) >= p.max {
		p.varrer(agora)
		if len(p.m) >= p.max {
			return ErrCapacidade
		}
	}
	p.m[ped.ID] = ped
	return nil
}

// Responder tira o pedido da memória se quem responde é o destino e a janela não passou.
// Uma resposta errada (outro serviço) não consome o pedido.
func (p *Pendentes) Responder(id, quem string, agora time.Time) (Pedido, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ped, ok := p.m[id]
	if !ok {
		return Pedido{}, ErrNaoEncontrado
	}
	if ped.Destino != quem {
		return Pedido{}, ErrOutroDestino
	}
	if !agora.Before(ped.Prazo) {
		delete(p.m, id)
		return Pedido{}, ErrVencido
	}
	delete(p.m, id)
	return ped, nil
}

// Remover apaga um pedido (quando a resposta ao solicitante não pôde ser montada).
func (p *Pendentes) Remover(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.m, id)
}

// CancelarServico apaga os pedidos em que o serviço é origem ou destino. Devolve quantos.
func (p *Pendentes) CancelarServico(nome string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for id, ped := range p.m {
		if ped.Origem == nome || ped.Destino == nome {
			delete(p.m, id)
			n++
		}
	}
	return n
}

// Varrer apaga os vencidos. Devolve quantos.
func (p *Pendentes) Varrer(agora time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.varrer(agora)
}

func (p *Pendentes) varrer(agora time.Time) int {
	n := 0
	for id, ped := range p.m {
		if !agora.Before(ped.Prazo) {
			delete(p.m, id)
			n++
		}
	}
	return n
}

// Tamanho devolve quantos pedidos estão pendentes.
func (p *Pendentes) Tamanho() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.m)
}
