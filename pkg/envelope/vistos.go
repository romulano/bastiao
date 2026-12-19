package envelope

import (
	"sync"
	"time"
)

// Vistos guarda, em memória, os ids já usados até a validade deles acabar. Tem teto de tamanho
// para não virar porta de esgotamento de memória.
type Vistos struct {
	mu       sync.Mutex
	ids      map[string]time.Time
	max      int
	varrerEm time.Time
}

// NovoVistos cria a memória com o teto informado (padrão 1.000.000 se max <= 0).
func NovoVistos(max int) *Vistos {
	if max <= 0 {
		max = 1_000_000
	}
	return &Vistos{ids: make(map[string]time.Time), max: max}
}

// Marcar registra o id até "ate". Devolve ErrRepetido se o id ainda está guardado.
func (v *Vistos) Marcar(id string, ate, agora time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if venc, ok := v.ids[id]; ok && agora.Before(venc) {
		return ErrRepetido
	}
	if agora.After(v.varrerEm) || len(v.ids) >= v.max {
		v.varrer(agora)
		v.varrerEm = agora.Add(10 * time.Second)
	}
	if len(v.ids) >= v.max {
		return ErrCapacidade
	}
	v.ids[id] = ate
	return nil
}

func (v *Vistos) varrer(agora time.Time) {
	for id, venc := range v.ids {
		if !agora.Before(venc) {
			delete(v.ids, id)
		}
	}
}

// Tamanho devolve quantos ids estão guardados.
func (v *Vistos) Tamanho() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.ids)
}
