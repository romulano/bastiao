// Package nucleo é a lógica do Bastião (PLANO §3): abrir o envelope de quem pede, conferir a
// permissão, selar o pacote para o destinatário e devolver; e o mesmo, invertido, para a
// resposta. O núcleo nunca abre conexão com ninguém: só recebe bytes e devolve bytes.
package nucleo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"bastiao/internal/auditoria"
	"bastiao/internal/chaves"
	"bastiao/internal/limite"
	"bastiao/internal/pendentes"
	"bastiao/internal/registro"
	"bastiao/pkg/envelope"
	"bastiao/pkg/identidade"
)

// Recusa é um erro com o status HTTP que vai para fora (sempre genérico) e o motivo, que vai só
// para a auditoria e o log.
type Recusa struct {
	Status int
	Motivo string
}

func (r *Recusa) Error() string { return r.Motivo }

func recusa(status int, formato string, args ...any) *Recusa {
	return &Recusa{Status: status, Motivo: fmt.Sprintf(formato, args...)}
}

// Opcoes ajusta o núcleo.
type Opcoes struct {
	Validade     time.Duration // validade do pacote (padrão 60 s)
	Tolerancia   time.Duration // tolerância de horário do envelope (padrão 30 s)
	Taxa, Rajada float64       // limite por serviço autenticado
	Relogio      func() time.Time
}

// Nucleo junta registro, chaves, pendentes, ids vistos, limite e auditoria.
type Nucleo struct {
	reg      *registro.Registro
	chaves   *chaves.Chaves
	pend     *pendentes.Pendentes
	vistos   *envelope.Vistos
	aud      *auditoria.Auditoria
	limite   *limite.Limitador
	log      *slog.Logger
	validade time.Duration
	tol      time.Duration
	relogio  func() time.Time
}

// Novo monta o núcleo.
func Novo(reg *registro.Registro, ch *chaves.Chaves, aud *auditoria.Auditoria, log *slog.Logger, o Opcoes) *Nucleo {
	if o.Validade <= 0 || o.Validade > envelope.ValidadeMaxima {
		o.Validade = 60 * time.Second
	}
	if o.Tolerancia <= 0 {
		o.Tolerancia = 30 * time.Second
	}
	if o.Taxa <= 0 {
		o.Taxa = 50
	}
	if o.Rajada <= 0 {
		o.Rajada = 100
	}
	if o.Relogio == nil {
		o.Relogio = time.Now
	}
	return &Nucleo{
		reg: reg, chaves: ch, aud: aud, log: log,
		pend:     pendentes.Novo(0),
		vistos:   envelope.NovoVistos(0),
		limite:   limite.Novo(o.Taxa, o.Rajada, 0),
		validade: o.Validade, tol: o.Tolerancia, relogio: o.Relogio,
	}
}

// Pendentes expõe a memória de pedidos (estado, revogação).
func (n *Nucleo) Pendentes() *pendentes.Pendentes { return n.pend }

// Varrer limpa pedidos vencidos; chamado periodicamente pelo servidor.
func (n *Nucleo) Varrer() int { return n.pend.Varrer(n.relogio()) }

type corpoCifrar struct {
	Para     string `json:"para"`
	Operacao string `json:"operacao"`
	Conteudo []byte `json:"conteudo"`
}

type respostaCifrar struct {
	Pacote   []byte    `json:"pacote"`
	ID       string    `json:"id"`
	Endereco string    `json:"endereco"`
	Expira   time.Time `json:"expira"`
}

type corpoResponder struct {
	Ref      string `json:"ref"`
	Status   string `json:"status"`
	Conteudo []byte `json:"conteudo"`
}

type respostaResponder struct {
	Pacote []byte `json:"pacote"`
}

// abrir lê o envelope de um serviço cadastrado, com horário e id de uso único conferidos.
func (n *Nucleo) abrir(ctx context.Context, dados []byte) (*envelope.Aberto, error) {
	ab := &envelope.Abridor{
		Eu:     envelope.NomeBastiao,
		Minhas: n.chaves.ParaAbrir(),
		ChavesDe: func(nome string) ([]identidade.Publica, error) {
			if nome == envelope.NomeBastiao {
				return nil, envelope.ErrRemetenteDesconhecido
			}
			return n.reg.Chaves(ctx, nome)
		},
		Vistos:     n.vistos,
		Tolerancia: n.tol,
		Relogio:    n.relogio,
	}
	return ab.Abrir(dados)
}

func (n *Nucleo) auditar(ctx context.Context, e auditoria.Evento) {
	if err := n.aud.Registrar(ctx, e); err != nil {
		n.log.Error("auditoria", "erro", err, "evento", e.Evento)
	}
}

// Cifrar atende /v1/cifrar (passos 1 e 2 do PLANO §3.1).
func (n *Nucleo) Cifrar(ctx context.Context, dados []byte) ([]byte, error) {
	ev := auditoria.Evento{Evento: "cifrar"}
	saida, err := n.cifrar(ctx, dados, &ev)
	if err != nil {
		ev.Resultado = "recusado: " + err.Error()
		n.auditar(ctx, ev)
		return nil, err
	}
	ev.Resultado = "ok"
	n.auditar(ctx, ev)
	return saida, nil
}

func (n *Nucleo) cifrar(ctx context.Context, dados []byte, ev *auditoria.Evento) ([]byte, error) {
	if cab, err := envelope.Cabecalho(dados); err == nil {
		ev.De = cab.De
	}
	ab, err := n.abrir(ctx, dados)
	if err != nil {
		return nil, recusa(403, "envelope: %v", err)
	}
	if !n.limite.Permitir(ab.De, n.relogio()) {
		return nil, recusa(429, "limite de taxa do serviço")
	}
	var c corpoCifrar
	if err := envelope.DecodificarCorpo(ab.Corpo, &c); err != nil {
		return nil, recusa(400, "corpo: %v", err)
	}
	clear(ab.Corpo)
	defer clear(c.Conteudo)
	ev.Para, ev.Operacao = c.Para, c.Operacao

	regra, ok, err := n.reg.Permitido(ctx, ab.De, c.Para, c.Operacao)
	if err != nil {
		return nil, fmt.Errorf("permissão: %w", err)
	}
	if !ok {
		return nil, recusa(403, "sem permissão %s → %s → %s", ab.De, c.Para, c.Operacao)
	}
	if len(c.Conteudo) > regra.Limite {
		return nil, recusa(413, "conteúdo de %d bytes acima do limite %d da operação", len(c.Conteudo), regra.Limite)
	}
	chavesDestino, err := n.reg.Chaves(ctx, c.Para)
	if err != nil {
		return nil, err
	}
	if len(chavesDestino) == 0 {
		return nil, recusa(403, "destino %s sem chave ativa", c.Para)
	}
	endereco, err := n.reg.Endereco(ctx, c.Para)
	if err != nil {
		return nil, recusa(403, "destino %s sem endereço", c.Para)
	}

	agora := n.relogio().UTC()
	p := envelope.Pacote{
		Tipo: envelope.TipoPedido, Origem: ab.De, Destino: c.Para, Operacao: c.Operacao,
		ID: envelope.NovoID(), Emitido: agora, Expira: agora.Add(n.validade), Conteudo: c.Conteudo,
	}
	ev.IDPedido = p.ID
	minha := n.chaves.Atual()
	defer minha.Zerar()
	pacote, err := envelope.FecharPacote(p, &minha, &chavesDestino[0])
	if err != nil {
		return nil, err
	}
	if err := n.pend.Registrar(pendentes.Pedido{
		ID: p.ID, Origem: ab.De, Destino: c.Para, Operacao: c.Operacao,
		Emitido: agora, Prazo: agora.Add(regra.Janela), Limite: regra.Limite,
	}, agora); err != nil {
		return nil, recusa(503, "pendentes: %v", err)
	}
	saida, _, err := envelope.Fechar(envelope.NomeBastiao, ab.De,
		respostaCifrar{Pacote: pacote, ID: p.ID, Endereco: endereco, Expira: p.Expira},
		&minha, &ab.ChaveRemetente, agora)
	if err != nil {
		n.pend.Remover(p.ID)
		return nil, err
	}
	return saida, nil
}

// Responder atende /v1/responder (passos 5 e 6 do PLANO §3.2).
func (n *Nucleo) Responder(ctx context.Context, dados []byte) ([]byte, error) {
	ev := auditoria.Evento{Evento: "responder"}
	saida, err := n.responder(ctx, dados, &ev)
	if err != nil {
		ev.Resultado = "recusado: " + err.Error()
		n.auditar(ctx, ev)
		return nil, err
	}
	ev.Resultado = "ok"
	n.auditar(ctx, ev)
	return saida, nil
}

func (n *Nucleo) responder(ctx context.Context, dados []byte, ev *auditoria.Evento) ([]byte, error) {
	if cab, err := envelope.Cabecalho(dados); err == nil {
		ev.De = cab.De
	}
	ab, err := n.abrir(ctx, dados)
	if err != nil {
		return nil, recusa(403, "envelope: %v", err)
	}
	// A resposta certa não gasta limite: cada uma corresponde a um pedido pendente, que já passou
	// pelo limite de quem pediu. Só resposta recusada gasta, para conter quem insiste com lixo
	// autenticado; com o balde vazio, nem é processada.
	chaveLimite := "resposta-recusada:" + ab.De
	if !n.limite.Tem(chaveLimite, n.relogio()) {
		return nil, recusa(429, "limite de respostas recusadas do serviço")
	}
	saida, err := n.responderAberto(ctx, ab, ev)
	if ComoRecusa(err) != nil {
		n.limite.Permitir(chaveLimite, n.relogio())
	}
	return saida, err
}

func (n *Nucleo) responderAberto(ctx context.Context, ab *envelope.Aberto, ev *auditoria.Evento) ([]byte, error) {
	var c corpoResponder
	if err := envelope.DecodificarCorpo(ab.Corpo, &c); err != nil {
		return nil, recusa(400, "corpo: %v", err)
	}
	clear(ab.Corpo)
	defer clear(c.Conteudo)
	ev.IDPedido = c.Ref
	if c.Status != envelope.StatusOK && c.Status != envelope.StatusErro {
		return nil, recusa(400, "status %q", c.Status)
	}

	agora := n.relogio().UTC()
	ped, err := n.pend.Responder(c.Ref, ab.De, agora)
	if err != nil {
		return nil, recusa(403, "resposta: %v", err)
	}
	ev.Para, ev.Operacao = ped.Origem, ped.Operacao
	if len(c.Conteudo) > ped.Limite {
		return nil, recusa(413, "resposta de %d bytes acima do limite %d da operação", len(c.Conteudo), ped.Limite)
	}
	chavesOrigem, err := n.reg.Chaves(ctx, ped.Origem)
	if err != nil {
		return nil, err
	}
	if len(chavesOrigem) == 0 {
		return nil, recusa(403, "origem %s sem chave ativa", ped.Origem)
	}

	p := envelope.Pacote{
		Tipo: envelope.TipoResposta, Origem: ab.De, Destino: ped.Origem, Operacao: ped.Operacao,
		ID: envelope.NovoID(), Ref: ped.ID, Emitido: agora, Expira: agora.Add(n.validade),
		Status: c.Status, Conteudo: c.Conteudo,
	}
	minha := n.chaves.Atual()
	defer minha.Zerar()
	pacote, err := envelope.FecharPacote(p, &minha, &chavesOrigem[0])
	if err != nil {
		return nil, err
	}
	saida, _, err := envelope.Fechar(envelope.NomeBastiao, ab.De, respostaResponder{Pacote: pacote}, &minha, &ab.ChaveRemetente, agora)
	return saida, err
}

// ComoRecusa extrai a recusa de um erro do núcleo (nil se for erro interno).
func ComoRecusa(err error) *Recusa {
	var r *Recusa
	if errors.As(err, &r) {
		return r
	}
	return nil
}
