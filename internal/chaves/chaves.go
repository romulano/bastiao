// Package chaves cuida das chaves privadas do próprio Bastião, na pasta /chaves (0700):
//
//	atual.chave     usada para selar tudo o que o Bastião envia
//	proxima.chave   preparada para a troca: já abre, ainda não sela
//	anterior.chave  a que saiu na troca: ainda abre, não sela mais
//
// Troca sem parar nada: preparar → os serviços passam a aceitar as duas públicas → promover →
// os serviços tiram a antiga → descartar.
package chaves

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"bastiao/pkg/identidade"
)

const (
	arqAtual    = "atual.chave"
	arqProxima  = "proxima.chave"
	arqAnterior = "anterior.chave"
)

// Chaves é o conjunto em memória, protegido para troca a quente.
type Chaves struct {
	dir      string
	mu       sync.RWMutex
	atual    identidade.Privada
	proxima  *identidade.Privada
	anterior *identidade.Privada
}

// Carregar lê as chaves de dir. Se não existir a atual, gera. Devolve também se gerou agora.
func Carregar(dir string) (*Chaves, bool, error) {
	if err := conferirPasta(dir); err != nil {
		return nil, false, err
	}
	atual, _, gerou, err := identidade.Garantir(filepath.Join(dir, arqAtual))
	if err != nil {
		return nil, false, err
	}
	c := &Chaves{dir: dir, atual: atual}
	if c.proxima, err = lerOpcional(filepath.Join(dir, arqProxima)); err != nil {
		return nil, false, err
	}
	if c.anterior, err = lerOpcional(filepath.Join(dir, arqAnterior)); err != nil {
		return nil, false, err
	}
	return c, gerou, nil
}

func conferirPasta(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("pasta das chaves: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("pasta das chaves %s não é uma pasta", dir)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("pasta das chaves %s com permissão %04o: precisa ser 0700", dir, perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uint32(os.Getuid()) { // #nosec G115 -- uid do Linux é uint32; Getuid só devolve -1 no Windows
		return fmt.Errorf("pasta das chaves %s pertence ao uid %d, não ao processo (%d)", dir, st.Uid, os.Getuid())
	}
	return nil
}

func lerOpcional(caminho string) (*identidade.Privada, error) {
	p, err := identidade.LerPrivada(caminho)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// Atual devolve a privada que sela.
func (c *Chaves) Atual() identidade.Privada {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.atual
}

// ParaAbrir devolve as privadas que abrem (atual, próxima, anterior).
func (c *Chaves) ParaAbrir() []identidade.Privada {
	c.mu.RLock()
	defer c.mu.RUnlock()
	lista := []identidade.Privada{c.atual}
	if c.proxima != nil {
		lista = append(lista, *c.proxima)
	}
	if c.anterior != nil {
		lista = append(lista, *c.anterior)
	}
	return lista
}

// Publicas devolve as públicas por papel.
func (c *Chaves) Publicas() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	m := map[string]string{}
	add := func(papel string, p *identidade.Privada) {
		if p == nil {
			return
		}
		if pub, err := p.Publica(); err == nil {
			m[papel] = pub.String()
		}
	}
	add("atual", &c.atual)
	add("proxima", c.proxima)
	add("anterior", c.anterior)
	return m
}

// Preparar gera a próxima chave. Ela passa a abrir na hora; ainda não sela.
func (c *Chaves) Preparar() (identidade.Publica, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxima != nil {
		return identidade.Publica{}, errors.New("já existe uma próxima chave: promova ou descarte antes")
	}
	pub, priv, err := identidade.Gerar()
	if err != nil {
		return pub, err
	}
	if err := identidade.SalvarPrivada(filepath.Join(c.dir, arqProxima), &priv); err != nil {
		return pub, err
	}
	c.proxima = &priv
	return pub, nil
}

// Promover faz a próxima virar a atual; a atual vira a anterior (ainda abre).
func (c *Chaves) Promover() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxima == nil {
		return errors.New("não há próxima chave: rode 'chave preparar' antes")
	}
	if c.anterior != nil {
		return errors.New("ainda existe uma chave anterior: rode 'chave descartar' antes")
	}
	atual := filepath.Join(c.dir, arqAtual)
	if err := os.Link(atual, filepath.Join(c.dir, arqAnterior)); err != nil {
		return fmt.Errorf("guardar a anterior: %w", err)
	}
	if err := os.Rename(filepath.Join(c.dir, arqProxima), atual); err != nil {
		_ = os.Remove(filepath.Join(c.dir, arqAnterior))
		return fmt.Errorf("promover: %w", err)
	}
	antiga := c.atual
	c.anterior = &antiga
	c.atual = *c.proxima
	c.proxima = nil
	return nil
}

// Descartar apaga a chave anterior (depois que todos os serviços pararam de usá-la).
func (c *Chaves) Descartar() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.anterior == nil {
		return errors.New("não há chave anterior")
	}
	if err := os.Remove(filepath.Join(c.dir, arqAnterior)); err != nil {
		return err
	}
	c.anterior.Zerar()
	c.anterior = nil
	return nil
}

// Arquivos devolve o conteúdo bruto dos arquivos de chave (para o backup).
func (c *Chaves) Arquivos() (map[string][]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	m := map[string][]byte{}
	for _, nome := range []string{arqAtual, arqProxima, arqAnterior} {
		b, err := os.ReadFile(filepath.Join(c.dir, nome)) // #nosec G304 -- nomes fixos na pasta das chaves
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		m[nome] = b
	}
	return m, nil
}

// NomesDeArquivo são os arquivos que o backup pode restaurar.
var NomesDeArquivo = []string{arqAtual, arqProxima, arqAnterior}
