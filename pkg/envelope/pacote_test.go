package envelope

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func (c *cenario) pacotePedido() Pacote {
	return Pacote{
		Tipo: TipoPedido, Origem: "servico-a", Destino: "servico-b", Operacao: "consultar",
		ID: NovoID(), Emitido: c.agora, Expira: c.agora.Add(60 * time.Second), Conteudo: []byte("segredo"),
	}
}

func TestPacoteIdaEVolta(t *testing.T) {
	c := novoCenario(t)
	p := c.pacotePedido()
	dados, err := FecharPacote(p, &c.bastiao.priv, &c.b.pub)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dados), "segredo") || strings.Contains(string(dados), "consultar") {
		t.Fatal("pacote mostra conteúdo em claro")
	}
	// A leva o pacote mas não consegue abrir
	if _, err := c.abridorServico("servico-b", c.a).AbrirPacote(dados); !errors.Is(err, ErrCifra) {
		t.Fatalf("quem leva abriu o pacote: %v", err)
	}
	got, err := c.abridorServico("servico-b", c.b).AbrirPacote(dados)
	if err != nil {
		t.Fatal(err)
	}
	if got.Origem != "servico-a" || string(got.Conteudo) != "segredo" || got.ID != p.ID {
		t.Fatalf("pacote = %+v", got)
	}
}

func TestPacoteUsoUnico(t *testing.T) {
	c := novoCenario(t)
	dados, _ := FecharPacote(c.pacotePedido(), &c.bastiao.priv, &c.b.pub)
	b := c.abridorServico("servico-b", c.b)
	if _, err := b.AbrirPacote(dados); err != nil {
		t.Fatal(err)
	}
	if _, err := b.AbrirPacote(dados); !errors.Is(err, ErrRepetido) {
		t.Fatalf("pacote usado duas vezes: %v", err)
	}
}

func TestPacoteVencido(t *testing.T) {
	c := novoCenario(t)
	dados, _ := FecharPacote(c.pacotePedido(), &c.bastiao.priv, &c.b.pub)
	b := c.abridorServico("servico-b", c.b)
	b.Relogio = func() time.Time { return c.agora.Add(60 * time.Second) }
	if _, err := b.AbrirPacote(dados); !errors.Is(err, ErrVencido) {
		t.Fatalf("pacote vencido: %v", err)
	}
	// dentro dos 60 s ainda vale (o horário do envelope não importa para o pacote)
	b.Relogio = func() time.Time { return c.agora.Add(59 * time.Second) }
	if _, err := b.AbrirPacote(dados); err != nil {
		t.Fatalf("pacote dentro da validade: %v", err)
	}
}

func TestPacoteNaoSeladoPeloBastiao(t *testing.T) {
	c := novoCenario(t)
	// A tenta fabricar um pacote para B com a própria chave, dizendo ser o Bastião.
	p := c.pacotePedido()
	dados, _, _ := Fechar(NomeBastiao, "servico-b", p, &c.a.priv, &c.b.pub, c.agora)
	if _, err := c.abridorServico("servico-b", c.b).AbrirPacote(dados); !errors.Is(err, ErrCifra) {
		t.Fatalf("aceitou pacote forjado: %v", err)
	}
}

func TestPacoteParaOutroDestino(t *testing.T) {
	c := novoCenario(t)
	p := c.pacotePedido()
	p.Destino = "servico-c"
	// cifrado para B, mas dentro diz servico-c: B recusa.
	dados, _, _ := Fechar(NomeBastiao, "servico-b", p, &c.bastiao.priv, &c.b.pub, c.agora)
	if _, err := c.abridorServico("servico-b", c.b).AbrirPacote(dados); !errors.Is(err, ErrDestino) {
		t.Fatalf("destino interno diferente: %v", err)
	}
}

func TestEnvelopeComumNaoEPacote(t *testing.T) {
	c := novoCenario(t)
	// envelope de serviço para serviço (sem passar pelo Bastião) é recusado como pacote
	dados, _, _ := Fechar("servico-a", "servico-b", c.pacotePedido(), &c.a.priv, &c.b.pub, c.agora)
	if _, err := c.abridorServico("servico-b", c.b).AbrirPacote(dados); !errors.Is(err, ErrRemetenteDesconhecido) {
		t.Fatalf("aceitou pacote que não veio do Bastião: %v", err)
	}
}

func TestPacoteMalformado(t *testing.T) {
	c := novoCenario(t)
	mexer := map[string]func(p *Pacote){
		"tipo desconhecido":   func(p *Pacote) { p.Tipo = "outro" },
		"validade longa":      func(p *Pacote) { p.Expira = p.Emitido.Add(ValidadeMaxima + time.Second) },
		"validade negativa":   func(p *Pacote) { p.Expira = p.Emitido.Add(-time.Second) },
		"id inválido":         func(p *Pacote) { p.ID = "abc" },
		"pedido com ref":      func(p *Pacote) { p.Ref = NovoID() },
		"resposta sem ref":    func(p *Pacote) { p.Tipo = TipoResposta; p.Status = StatusOK },
		"resposta sem status": func(p *Pacote) { p.Tipo = TipoResposta; p.Ref = NovoID() },
		"origem inválida":     func(p *Pacote) { p.Origem = "A B" },
		"do futuro":           func(p *Pacote) { p.Emitido = c.agora.Add(time.Minute); p.Expira = p.Emitido.Add(time.Minute) },
	}
	for nome, f := range mexer {
		t.Run(nome, func(t *testing.T) {
			p := c.pacotePedido()
			f(&p)
			dados, _, err := Fechar(NomeBastiao, "servico-b", p, &c.bastiao.priv, &c.b.pub, c.agora)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.abridorServico("servico-b", c.b).AbrirPacote(dados); err == nil {
				t.Fatal("aceitou")
			}
		})
	}
}

func TestVistosTeto(t *testing.T) {
	v := NovoVistos(2)
	agora := time.Now()
	if v.Marcar("a", agora.Add(time.Minute), agora) != nil || v.Marcar("b", agora.Add(time.Minute), agora) != nil {
		t.Fatal("não marcou")
	}
	if err := v.Marcar("c", agora.Add(time.Minute), agora); !errors.Is(err, ErrCapacidade) {
		t.Fatalf("teto: %v", err)
	}
	// depois de vencer, libera espaço e o id pode voltar
	depois := agora.Add(2 * time.Minute)
	if err := v.Marcar("c", depois.Add(time.Minute), depois); err != nil {
		t.Fatalf("varredura: %v", err)
	}
	if err := v.Marcar("a", depois.Add(time.Minute), depois); err != nil {
		t.Fatalf("id vencido não liberou: %v", err)
	}
}

func TestPacoteJSONNaoTemCampoExtra(t *testing.T) {
	c := novoCenario(t)
	p := c.pacotePedido()
	b, _ := json.Marshal(p)
	var m map[string]any
	json.Unmarshal(b, &m)
	if _, ok := m["ref"]; ok {
		t.Fatal("pedido serializa ref vazio")
	}
}
