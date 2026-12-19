// Package envelope é o formato único de mensagem do Bastião (PLANO §2).
//
// Um envelope tem um cabeçalho aberto (versão, de, para, nonce) e um corpo fechado com NaCl box:
// cifrado com a pública de quem recebe e autenticado pela privada de quem envia. Dentro do box vão
// de novo "de" e "para", mais um id aleatório e o horário; quem abre confere que batem com o
// cabeçalho, que o horário está dentro da tolerância e que o id nunca foi visto.
//
// Um pacote é um envelope do Bastião para um serviço, com validade própria (60 s) e id de uso único.
package envelope

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"golang.org/x/crypto/nacl/box"

	"bastiao/pkg/identidade"
)

// Versao do formato do envelope.
const Versao = 1

// NomeBastiao é o nome reservado do Bastião nos envelopes.
const NomeBastiao = "bastiao"

// LimiteEnvelope é o maior envelope aceito, em bytes (texto JSON).
const LimiteEnvelope = 4 << 20

// Erros de abertura. Quem responde para fora deve usar uma recusa genérica; estes servem para a
// auditoria e para os testes.
var (
	ErrFormato               = errors.New("formato inválido")
	ErrVersao                = errors.New("versão desconhecida")
	ErrDestino               = errors.New("não é para mim")
	ErrRemetenteDesconhecido = errors.New("remetente desconhecido")
	ErrCifra                 = errors.New("não abriu: chave errada ou conteúdo adulterado")
	ErrCabecalho             = errors.New("cabeçalho não confere com o conteúdo")
	ErrHorario               = errors.New("horário fora da tolerância")
	ErrRepetido              = errors.New("id repetido")
	ErrCapacidade            = errors.New("memória de ids cheia")
	ErrVencido               = errors.New("pacote vencido")
	ErrPacote                = errors.New("pacote inválido")
)

var (
	padraoNome = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,39}$`)
	padraoID   = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// NomeValido diz se o nome de participante segue o padrão (2 a 40 de a-z, 0-9 e hífen).
func NomeValido(nome string) bool { return padraoNome.MatchString(nome) }

// NovoID devolve 128 bits aleatórios em hexadecimal.
func NovoID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand falhou: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// Envelope é a forma que trafega na rede.
type Envelope struct {
	V     int    `json:"v"`
	De    string `json:"de"`
	Para  string `json:"para"`
	Nonce []byte `json:"nonce"`
	Cifra []byte `json:"cifra"`
}

type interno struct {
	De    string          `json:"de"`
	Para  string          `json:"para"`
	ID    string          `json:"id"`
	Em    time.Time       `json:"em"`
	Corpo json.RawMessage `json:"corpo"`
}

// Aberto é o resultado de abrir um envelope.
type Aberto struct {
	De, Para, ID string
	Em           time.Time
	Corpo        json.RawMessage
	// ChaveRemetente é a chave pública do remetente que abriu o envelope (útil na troca de
	// chave: a resposta vai cifrada para a mesma chave).
	ChaveRemetente identidade.Publica
}

// Fechar monta um envelope de "de" para "para" com o corpo serializado em JSON.
// Devolve os bytes do envelope e o id gerado.
func Fechar(de, para string, corpo any, minha *identidade.Privada, destino *identidade.Publica, agora time.Time) ([]byte, string, error) {
	if !NomeValido(de) && de != NomeBastiao || !NomeValido(para) && para != NomeBastiao {
		return nil, "", fmt.Errorf("envelope: nome inválido (de %q, para %q)", de, para)
	}
	corpoJSON, err := json.Marshal(corpo)
	if err != nil {
		return nil, "", fmt.Errorf("envelope: corpo: %w", err)
	}
	id := NovoID()
	claro, err := json.Marshal(interno{De: de, Para: para, ID: id, Em: agora.UTC(), Corpo: corpoJSON})
	if err != nil {
		return nil, "", err
	}
	defer clear(claro)
	defer clear(corpoJSON)

	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, "", err
	}
	cifra := box.Seal(nil, claro, &nonce, (*[32]byte)(destino), (*[32]byte)(minha))
	saida, err := json.Marshal(Envelope{V: Versao, De: de, Para: para, Nonce: nonce[:], Cifra: cifra})
	if err != nil {
		return nil, "", err
	}
	return saida, id, nil
}

// Cabecalho lê só o cabeçalho aberto, sem abrir nada (para saber de quem buscar a chave).
func Cabecalho(dados []byte) (Envelope, error) {
	var e Envelope
	if len(dados) > LimiteEnvelope {
		return e, ErrFormato
	}
	if err := decodificarEstrito(dados, &e); err != nil {
		return e, ErrFormato
	}
	if e.V != Versao {
		return e, ErrVersao
	}
	if !nomeOuBastiao(e.De) || !nomeOuBastiao(e.Para) || len(e.Nonce) != 24 || len(e.Cifra) < box.Overhead {
		return e, ErrFormato
	}
	return e, nil
}

func nomeOuBastiao(n string) bool { return n == NomeBastiao || NomeValido(n) }

// Chaves devolve as chaves públicas válidas de um participante (mais de uma só na troca de chave).
type Chaves func(nome string) ([]identidade.Publica, error)

// Abridor abre envelopes destinados a Eu.
type Abridor struct {
	Eu         string
	Minhas     []identidade.Privada // a primeira é a atual; as outras valem durante a troca
	ChavesDe   Chaves
	Vistos     *Vistos
	Tolerancia time.Duration // diferença máxima de horário aceita (padrão 30 s)
	Relogio    func() time.Time
}

func (a *Abridor) agora() time.Time {
	if a.Relogio != nil {
		return a.Relogio()
	}
	return time.Now()
}

func (a *Abridor) tolerancia() time.Duration {
	if a.Tolerancia > 0 {
		return a.Tolerancia
	}
	return 30 * time.Second
}

// abrirBruto decifra e confere o cabeçalho, sem conferir horário nem repetição.
func (a *Abridor) abrirBruto(dados []byte) (*Aberto, error) {
	e, err := Cabecalho(dados)
	if err != nil {
		return nil, err
	}
	if e.Para != a.Eu {
		return nil, ErrDestino
	}
	remetentes, err := a.ChavesDe(e.De)
	if err != nil || len(remetentes) == 0 {
		return nil, ErrRemetenteDesconhecido
	}
	nonce := (*[24]byte)(e.Nonce)
	var claro []byte
	var chave identidade.Publica
	abriu := false
	for i := range a.Minhas {
		for j := range remetentes {
			if c, ok := box.Open(nil, e.Cifra, nonce, (*[32]byte)(&remetentes[j]), (*[32]byte)(&a.Minhas[i])); ok {
				claro, chave, abriu = c, remetentes[j], true
				break
			}
		}
		if abriu {
			break
		}
	}
	if !abriu {
		return nil, ErrCifra
	}
	defer clear(claro)

	var in interno
	if err := decodificarEstrito(claro, &in); err != nil {
		return nil, ErrFormato
	}
	if in.De != e.De || in.Para != e.Para {
		return nil, ErrCabecalho
	}
	if !padraoID.MatchString(in.ID) || len(in.Corpo) == 0 {
		return nil, ErrFormato
	}
	corpo := make(json.RawMessage, len(in.Corpo))
	copy(corpo, in.Corpo)
	return &Aberto{De: in.De, Para: in.Para, ID: in.ID, Em: in.Em, Corpo: corpo, ChaveRemetente: chave}, nil
}

// Abrir abre um envelope e confere horário (± tolerância) e id de uso único.
func (a *Abridor) Abrir(dados []byte) (*Aberto, error) {
	ab, err := a.abrirBruto(dados)
	if err != nil {
		return nil, err
	}
	agora, tol := a.agora(), a.tolerancia()
	if ab.Em.Before(agora.Add(-tol)) || ab.Em.After(agora.Add(tol)) {
		return nil, ErrHorario
	}
	if a.Vistos != nil {
		if err := a.Vistos.Marcar(ab.De+"/"+ab.ID, ab.Em.Add(2*tol), agora); err != nil {
			return nil, err
		}
	}
	return ab, nil
}

// DecodificarCorpo lê o corpo num tipo, recusando campo desconhecido e lixo depois do JSON.
func DecodificarCorpo(corpo json.RawMessage, v any) error {
	if err := decodificarEstrito(corpo, v); err != nil {
		return fmt.Errorf("%w: %v", ErrFormato, err)
	}
	return nil
}

func decodificarEstrito(dados []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(dados))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if len(bytes.TrimSpace(dados[dec.InputOffset():])) != 0 {
		return errors.New("dados depois do JSON")
	}
	return nil
}
