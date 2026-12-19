package envelope

import (
	"time"

	"bastiao/pkg/identidade"
)

// Tipos de pacote.
const (
	TipoPedido   = "pedido"
	TipoResposta = "resposta"
)

// Status de uma resposta.
const (
	StatusOK   = "ok"
	StatusErro = "erro"
)

// ValidadeMaxima é o teto da validade de um pacote, qualquer que seja a configuração.
const ValidadeMaxima = 5 * time.Minute

// Pacote é o corpo de um envelope do Bastião para o destinatário (PLANO §2.2). Quem o leva não
// consegue ler nem alterar.
type Pacote struct {
	Tipo     string    `json:"tipo"`
	Origem   string    `json:"origem"`
	Destino  string    `json:"destino"`
	Operacao string    `json:"operacao"`
	ID       string    `json:"id"`
	Ref      string    `json:"ref,omitempty"`
	Emitido  time.Time `json:"emitido"`
	Expira   time.Time `json:"expira"`
	Status   string    `json:"status,omitempty"`
	Conteudo []byte    `json:"conteudo"`
}

// FecharPacote sela o pacote do Bastião para p.Destino.
func FecharPacote(p Pacote, bastiao *identidade.Privada, destino *identidade.Publica) ([]byte, error) {
	dados, _, err := Fechar(NomeBastiao, p.Destino, p, bastiao, destino, p.Emitido)
	return dados, err
}

// AbrirPacote abre um pacote destinado a Eu e confere: veio do Bastião (ChavesDe("bastiao")),
// destino certo, tipo conhecido, não venceu e o id nunca foi usado.
func (a *Abridor) AbrirPacote(dados []byte) (*Pacote, error) {
	ab, err := a.abrirBruto(dados)
	if err != nil {
		return nil, err
	}
	if ab.De != NomeBastiao {
		return nil, ErrRemetenteDesconhecido
	}
	var p Pacote
	if err := DecodificarCorpo(ab.Corpo, &p); err != nil {
		return nil, err
	}
	clear(ab.Corpo)
	if p.Destino != a.Eu {
		return nil, ErrDestino
	}
	if err := conferirPacote(&p); err != nil {
		return nil, err
	}
	agora, tol := a.agora(), a.tolerancia()
	if p.Emitido.After(agora.Add(tol)) {
		return nil, ErrHorario
	}
	if !agora.Before(p.Expira) {
		return nil, ErrVencido
	}
	if a.Vistos != nil {
		if err := a.Vistos.Marcar("pacote/"+p.ID, p.Expira.Add(tol), agora); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

func conferirPacote(p *Pacote) error {
	switch {
	case p.Tipo != TipoPedido && p.Tipo != TipoResposta,
		!NomeValido(p.Origem), !NomeValido(p.Destino),
		p.Operacao == "" || len(p.Operacao) > 64,
		!padraoID.MatchString(p.ID),
		p.Expira.Sub(p.Emitido) <= 0 || p.Expira.Sub(p.Emitido) > ValidadeMaxima:
		return ErrPacote
	}
	if p.Tipo == TipoResposta {
		if !padraoID.MatchString(p.Ref) || (p.Status != StatusOK && p.Status != StatusErro) {
			return ErrPacote
		}
	} else if p.Ref != "" || p.Status != "" {
		return ErrPacote
	}
	return nil
}
