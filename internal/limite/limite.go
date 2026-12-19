// Package limite é um limitador de taxa por chave (balde de fichas), em memória.
package limite

import (
	"sync"
	"time"
)

type balde struct {
	fichas float64
	visto  time.Time
}

// Limitador permite até "rajada" pedidos de uma vez e repõe "taxa" por segundo, por chave.
type Limitador struct {
	mu     sync.Mutex
	taxa   float64
	rajada float64
	baldes map[string]*balde
	max    int
}

// Novo cria o limitador. max é o teto de chaves guardadas (padrão 100.000).
func Novo(taxa, rajada float64, max int) *Limitador {
	if max <= 0 {
		max = 100_000
	}
	return &Limitador{taxa: taxa, rajada: rajada, baldes: make(map[string]*balde), max: max}
}

// Permitir gasta uma ficha da chave, se houver.
func (l *Limitador) Permitir(chave string, agora time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.baldes[chave]
	if !ok {
		if len(l.baldes) >= l.max {
			l.limpar(agora)
			if len(l.baldes) >= l.max {
				return false
			}
		}
		b = &balde{fichas: l.rajada, visto: agora}
		l.baldes[chave] = b
	}
	if d := agora.Sub(b.visto).Seconds(); d > 0 {
		b.fichas = min(l.rajada, b.fichas+d*l.taxa)
	}
	b.visto = agora
	if b.fichas < 1 {
		return false
	}
	b.fichas--
	return true
}

// Tem diz se a chave ainda tem ficha, sem gastar. Chave nunca vista tem o balde cheio.
func (l *Limitador) Tem(chave string, agora time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.baldes[chave]
	if !ok {
		return l.rajada >= 1
	}
	return min(l.rajada, b.fichas+max(0, agora.Sub(b.visto).Seconds())*l.taxa) >= 1
}

// limpar tira os baldes cheios (sem uso recente), que não precisam ser lembrados.
func (l *Limitador) limpar(agora time.Time) {
	for k, b := range l.baldes {
		if b.fichas+agora.Sub(b.visto).Seconds()*l.taxa >= l.rajada {
			delete(l.baldes, k)
		}
	}
}
