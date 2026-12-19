package envelope

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"bastiao/pkg/identidade"
)

type par struct {
	pub  identidade.Publica
	priv identidade.Privada
}

func novoPar(t testing.TB) par {
	t.Helper()
	pub, priv, err := identidade.Gerar()
	if err != nil {
		t.Fatal(err)
	}
	return par{pub, priv}
}

type cenario struct {
	a, b, bastiao par
	agora         time.Time
}

func novoCenario(t testing.TB) *cenario {
	return &cenario{a: novoPar(t), b: novoPar(t), bastiao: novoPar(t), agora: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
}

// abridor do Bastião: conhece a e b.
func (c *cenario) abridorBastiao() *Abridor {
	return &Abridor{
		Eu:     NomeBastiao,
		Minhas: []identidade.Privada{c.bastiao.priv},
		ChavesDe: func(n string) ([]identidade.Publica, error) {
			switch n {
			case "servico-a":
				return []identidade.Publica{c.a.pub}, nil
			case "servico-b":
				return []identidade.Publica{c.b.pub}, nil
			}
			return nil, errors.New("não existe")
		},
		Vistos:  NovoVistos(0),
		Relogio: func() time.Time { return c.agora },
	}
}

// abridor de um serviço: só conhece o Bastião.
func (c *cenario) abridorServico(nome string, p par) *Abridor {
	return &Abridor{
		Eu:     nome,
		Minhas: []identidade.Privada{p.priv},
		ChavesDe: func(n string) ([]identidade.Publica, error) {
			if n == NomeBastiao {
				return []identidade.Publica{c.bastiao.pub}, nil
			}
			return nil, errors.New("desconhecido")
		},
		Vistos:  NovoVistos(0),
		Relogio: func() time.Time { return c.agora },
	}
}

type corpoTeste struct {
	Texto string `json:"texto"`
}

func (c *cenario) fecharAParaBastiao(t testing.TB, texto string) []byte {
	t.Helper()
	dados, _, err := Fechar("servico-a", NomeBastiao, corpoTeste{texto}, &c.a.priv, &c.bastiao.pub, c.agora)
	if err != nil {
		t.Fatal(err)
	}
	return dados
}

func TestIdaEVolta(t *testing.T) {
	c := novoCenario(t)
	dados := c.fecharAParaBastiao(t, "olá")
	if strings.Contains(string(dados), "olá") || strings.Contains(string(dados), "texto") {
		t.Fatal("conteúdo aparece em claro no envelope")
	}
	ab, err := c.abridorBastiao().Abrir(dados)
	if err != nil {
		t.Fatal(err)
	}
	var corpo corpoTeste
	if err := DecodificarCorpo(ab.Corpo, &corpo); err != nil || corpo.Texto != "olá" {
		t.Fatalf("corpo = %+v, err = %v", corpo, err)
	}
	if ab.De != "servico-a" || ab.ChaveRemetente != c.a.pub {
		t.Fatalf("remetente errado: %+v", ab)
	}
}

func TestSoODestinatarioAbre(t *testing.T) {
	c := novoCenario(t)
	dados := c.fecharAParaBastiao(t, "x")
	// serviço B finge ser o Bastião: tem outra privada
	falso := c.abridorBastiao()
	falso.Minhas = []identidade.Privada{c.b.priv}
	if _, err := falso.Abrir(dados); !errors.Is(err, ErrCifra) {
		t.Fatalf("outra chave abriu: %v", err)
	}
	// destinatário no cabeçalho é outro
	b := c.abridorServico("servico-b", c.b)
	if _, err := b.Abrir(dados); !errors.Is(err, ErrDestino) {
		t.Fatalf("destino: %v", err)
	}
}

func TestRemetenteFalso(t *testing.T) {
	c := novoCenario(t)
	intruso := novoPar(t)
	// intruso fecha dizendo ser servico-a, com a chave dele
	dados, _, err := Fechar("servico-a", NomeBastiao, corpoTeste{"x"}, &intruso.priv, &c.bastiao.pub, c.agora)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.abridorBastiao().Abrir(dados); !errors.Is(err, ErrCifra) {
		t.Fatalf("aceitou remetente falso: %v", err)
	}
	// remetente que não existe
	dados, _, _ = Fechar("servico-z", NomeBastiao, corpoTeste{"x"}, &intruso.priv, &c.bastiao.pub, c.agora)
	if _, err := c.abridorBastiao().Abrir(dados); !errors.Is(err, ErrRemetenteDesconhecido) {
		t.Fatalf("remetente desconhecido: %v", err)
	}
}

func TestQualquerByteAlteradoERecusado(t *testing.T) {
	c := novoCenario(t)
	dados := c.fecharAParaBastiao(t, "conteúdo de teste")
	var e Envelope
	json.Unmarshal(dados, &e)
	for i := range e.Cifra {
		alterado := e
		alterado.Cifra = append([]byte(nil), e.Cifra...)
		alterado.Cifra[i] ^= 0x01
		b, _ := json.Marshal(alterado)
		if _, err := c.abridorBastiao().Abrir(b); err == nil {
			t.Fatalf("aceitou cifra com byte %d alterado", i)
		}
	}
	for i := range e.Nonce {
		alterado := e
		alterado.Nonce = append([]byte(nil), e.Nonce...)
		alterado.Nonce[i] ^= 0x01
		b, _ := json.Marshal(alterado)
		if _, err := c.abridorBastiao().Abrir(b); err == nil {
			t.Fatalf("aceitou nonce com byte %d alterado", i)
		}
	}
}

func TestCabecalhoTrocadoERecusado(t *testing.T) {
	c := novoCenario(t)
	// B manda para o Bastião; alguém reescreve o cabeçalho dizendo que veio de A.
	dados, _, _ := Fechar("servico-b", NomeBastiao, corpoTeste{"x"}, &c.b.priv, &c.bastiao.pub, c.agora)
	var e Envelope
	json.Unmarshal(dados, &e)
	e.De = "servico-a"
	trocado, _ := json.Marshal(e)
	if _, err := c.abridorBastiao().Abrir(trocado); err == nil {
		t.Fatal("aceitou cabeçalho trocado")
	}
}

func TestReenvioERecusado(t *testing.T) {
	c := novoCenario(t)
	dados := c.fecharAParaBastiao(t, "x")
	ab := c.abridorBastiao()
	if _, err := ab.Abrir(dados); err != nil {
		t.Fatal(err)
	}
	if _, err := ab.Abrir(dados); !errors.Is(err, ErrRepetido) {
		t.Fatalf("reenvio: %v", err)
	}
}

func TestHorario(t *testing.T) {
	c := novoCenario(t)
	dados := c.fecharAParaBastiao(t, "x")
	ab := c.abridorBastiao()
	ab.Relogio = func() time.Time { return c.agora.Add(31 * time.Second) }
	if _, err := ab.Abrir(dados); !errors.Is(err, ErrHorario) {
		t.Fatalf("envelope velho: %v", err)
	}
	ab.Relogio = func() time.Time { return c.agora.Add(-31 * time.Second) }
	if _, err := ab.Abrir(dados); !errors.Is(err, ErrHorario) {
		t.Fatalf("envelope do futuro: %v", err)
	}
}

func TestFormatosRecusados(t *testing.T) {
	c := novoCenario(t)
	ab := c.abridorBastiao()
	valido := c.fecharAParaBastiao(t, "x")
	casos := map[string]string{
		"vazio":         ``,
		"não json":      `oi`,
		"versão 2":      strings.Replace(string(valido), `"v":1`, `"v":2`, 1),
		"campo extra":   strings.Replace(string(valido), `{"v":1`, `{"x":1,"v":1`, 1),
		"lixo no fim":   string(valido) + "}",
		"nome inválido": strings.Replace(string(valido), `"de":"servico-a"`, `"de":"Servico A"`, 1),
		"nonce curto":   `{"v":1,"de":"servico-a","para":"bastiao","nonce":"AAAA","cifra":"` + strings.Repeat("A", 40) + `"}`,
		"cifra pequena": `{"v":1,"de":"servico-a","para":"bastiao","nonce":"` + strings.Repeat("A", 32) + `","cifra":"AAAA"}`,
		"gigante":       `{"v":1,"de":"` + strings.Repeat("a", LimiteEnvelope) + `"}`,
	}
	for nome, s := range casos {
		t.Run(nome, func(t *testing.T) {
			if _, err := ab.Abrir([]byte(s)); err == nil {
				t.Fatal("aceitou")
			}
		})
	}
}

func TestTrocaDeChave(t *testing.T) {
	c := novoCenario(t)
	nova := novoPar(t)
	// A já usa a chave nova; o Bastião conhece as duas.
	ab := c.abridorBastiao()
	ab.ChavesDe = func(string) ([]identidade.Publica, error) { return []identidade.Publica{nova.pub, c.a.pub}, nil }
	dados, _, _ := Fechar("servico-a", NomeBastiao, corpoTeste{"x"}, &c.a.priv, &c.bastiao.pub, c.agora)
	aberto, err := ab.Abrir(dados)
	if err != nil || aberto.ChaveRemetente != c.a.pub {
		t.Fatalf("chave antiga durante a troca: %v", err)
	}
	// Bastião com duas privadas (atual e próxima) abre o que foi cifrado para qualquer uma.
	proxima := novoPar(t)
	ab.Minhas = []identidade.Privada{c.bastiao.priv, proxima.priv}
	dados, _, _ = Fechar("servico-a", NomeBastiao, corpoTeste{"x"}, &nova.priv, &proxima.pub, c.agora)
	if _, err := ab.Abrir(dados); err != nil {
		t.Fatalf("privada próxima do Bastião: %v", err)
	}
}

func FuzzAbrir(f *testing.F) {
	c := novoCenario(f)
	f.Add(c.fecharAParaBastiao(f, "semente"))
	f.Add([]byte(`{"v":1,"de":"servico-a","para":"bastiao","nonce":"","cifra":""}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, dados []byte) {
		ab := c.abridorBastiao()
		ab.Vistos = nil
		if aberto, err := ab.Abrir(dados); err == nil && aberto.De != "servico-a" && aberto.De != "servico-b" {
			t.Fatalf("abriu envelope de remetente %q", aberto.De)
		}
		s := c.abridorServico("servico-b", c.b)
		s.Vistos = nil
		_, _ = s.AbrirPacote(dados)
	})
}
