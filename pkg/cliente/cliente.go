// Package cliente é o SDK Go para um serviço conversar com outro pelo Bastião (PLANO §8).
//
// Quem pede usa Pedir; quem atende monta Atender na rota /bastiao/v1/receber. O serviço conhece
// só a própria chave privada e a pública do Bastião: nunca a chave de outro serviço.
package cliente

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bastiao/pkg/envelope"
	"bastiao/pkg/identidade"
)

// RotaReceber é a rota que todo serviço que atende expõe na bastiao_net.
const RotaReceber = "/bastiao/v1/receber"

const limiteResposta = envelope.LimiteEnvelope

// Config do cliente.
type Config struct {
	Nome         string        // nome do serviço, como cadastrado no Bastião
	URL          string        // ex.: http://bastiao:8080
	ChavePrivada string        // caminho(s) do arquivo da privada; vírgula separa (troca de chave: a primeira sela)
	ChaveBastiao string        // pública(s) do Bastião, "bastiao1:...", vírgula separa (troca de chave)
	GerarChave   bool          // gera a privada se o arquivo (o primeiro) não existir
	HTTP         *http.Client  // opcional
	Tolerancia   time.Duration // opcional (padrão 30 s)
}

// Cliente fala com o Bastião e com outros serviços.
type Cliente struct {
	nome    string
	url     string
	minhas  []identidade.Privada
	publica identidade.Publica
	bastiao []identidade.Publica
	http    *http.Client
	abridor *envelope.Abridor
}

// Erro é um erro que a operação quer mostrar a quem pediu. Qualquer outro erro vira
// "erro interno" na resposta, para não vazar detalhe.
type Erro struct{ Mensagem string }

func (e *Erro) Error() string { return e.Mensagem }

// ErroRemoto é o erro que o serviço chamado devolveu (status "erro").
type ErroRemoto struct {
	Servico  string
	Mensagem string
}

func (e *ErroRemoto) Error() string {
	return fmt.Sprintf("%s respondeu erro: %s", e.Servico, e.Mensagem)
}

// ErrRecusado indica que o Bastião ou o destino recusou (motivo fica na auditoria do Bastião).
var ErrRecusado = errors.New("recusado")

// ErrLimite indica que o Bastião pediu calma (limite de taxa). Dá para tentar de novo depois.
var ErrLimite = errors.New("limite de taxa: tente de novo em instantes")

// Novo carrega as chaves e prepara o cliente.
func Novo(cfg Config) (*Cliente, error) {
	if !envelope.NomeValido(cfg.Nome) || cfg.Nome == envelope.NomeBastiao {
		return nil, fmt.Errorf("cliente: nome inválido %q", cfg.Nome)
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("cliente: URL do Bastião inválida %q", cfg.URL)
	}
	bastiao, err := identidade.LerPublicas(cfg.ChaveBastiao)
	if err != nil {
		return nil, fmt.Errorf("cliente: chave do Bastião: %w", err)
	}
	var minhas []identidade.Privada
	var publica identidade.Publica
	for i, caminho := range strings.Split(cfg.ChavePrivada, ",") {
		caminho = strings.TrimSpace(caminho)
		if caminho == "" {
			continue
		}
		var priv identidade.Privada
		var pub identidade.Publica
		if i == 0 && cfg.GerarChave {
			priv, pub, _, err = identidade.Garantir(caminho)
		} else {
			priv, err = identidade.LerPrivada(caminho)
			if err == nil {
				pub, err = priv.Publica()
			}
		}
		if err != nil {
			return nil, fmt.Errorf("cliente: %w", err)
		}
		if len(minhas) == 0 {
			publica = pub
		}
		minhas = append(minhas, priv)
	}
	if len(minhas) == 0 {
		return nil, errors.New("cliente: nenhuma chave privada informada")
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	c := &Cliente{nome: cfg.Nome, url: strings.TrimRight(cfg.URL, "/"), minhas: minhas, publica: publica, bastiao: bastiao, http: hc}
	c.abridor = &envelope.Abridor{
		Eu:     cfg.Nome,
		Minhas: minhas,
		ChavesDe: func(n string) ([]identidade.Publica, error) {
			if n == envelope.NomeBastiao {
				return c.bastiao, nil
			}
			return nil, envelope.ErrRemetenteDesconhecido
		},
		Vistos:     envelope.NovoVistos(0),
		Tolerancia: cfg.Tolerancia,
	}
	return c, nil
}

// Publica devolve a chave pública do serviço (para cadastrar no Bastião).
func (c *Cliente) Publica() identidade.Publica { return c.publica }

// Nome devolve o nome do serviço.
func (c *Cliente) Nome() string { return c.nome }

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

// fecharParaBastiao monta um envelope deste serviço para o Bastião.
func (c *Cliente) fecharParaBastiao(corpo any) ([]byte, error) {
	dados, _, err := envelope.Fechar(c.nome, envelope.NomeBastiao, corpo, &c.minhas[0], &c.bastiao[0], time.Now())
	return dados, err
}

// postar envia bytes e devolve o corpo da resposta 200.
func (c *Cliente) postar(ctx context.Context, url string, dados []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(dados))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	corpo, err := io.ReadAll(io.LimitReader(resp.Body, limiteResposta+1))
	if err != nil {
		return nil, err
	}
	if len(corpo) > limiteResposta {
		return nil, errors.New("resposta grande demais")
	}
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusForbidden:
			return nil, fmt.Errorf("%w (%s)", ErrRecusado, url)
		case http.StatusTooManyRequests:
			return nil, fmt.Errorf("%w (%s)", ErrLimite, url)
		}
		return nil, fmt.Errorf("%s respondeu %d: %s", url, resp.StatusCode, strings.TrimSpace(string(corpo)))
	}
	return corpo, nil
}

// Pedir pede a operação ao destino e devolve a resposta já conferida e aberta
// (passos 1, 2, 3, 7 e 8 do PLANO §3).
func (c *Cliente) Pedir(ctx context.Context, destino, operacao string, conteudo []byte) ([]byte, error) {
	env, err := c.fecharParaBastiao(corpoCifrar{Para: destino, Operacao: operacao, Conteudo: conteudo})
	if err != nil {
		return nil, err
	}
	bruto, err := c.postar(ctx, c.url+"/v1/cifrar", env)
	if err != nil {
		return nil, fmt.Errorf("bastião: %w", err)
	}
	ab, err := c.abridor.Abrir(bruto)
	if err == nil && ab.De != envelope.NomeBastiao {
		err = envelope.ErrRemetenteDesconhecido
	}
	if err != nil {
		return nil, fmt.Errorf("resposta do bastião não confere: %w", err)
	}
	var rc respostaCifrar
	if err := envelope.DecodificarCorpo(ab.Corpo, &rc); err != nil {
		return nil, err
	}
	if _, err := url.Parse(rc.Endereco); err != nil || !strings.HasPrefix(rc.Endereco, "http") {
		return nil, fmt.Errorf("endereço do destino inválido: %q", rc.Endereco)
	}

	bruto, err = c.postar(ctx, rc.Endereco+RotaReceber, rc.Pacote)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", destino, err)
	}
	p, err := c.abridor.AbrirPacote(bruto)
	if err != nil {
		return nil, fmt.Errorf("resposta de %s não confere: %w", destino, err)
	}
	if p.Tipo != envelope.TipoResposta || p.Ref != rc.ID || p.Origem != destino || p.Operacao != operacao {
		return nil, fmt.Errorf("resposta de %s não é deste pedido", destino)
	}
	if p.Status != envelope.StatusOK {
		return nil, &ErroRemoto{Servico: destino, Mensagem: string(p.Conteudo)}
	}
	return p.Conteudo, nil
}

// Operacao atende um pedido. origem é o serviço que pediu, conforme o Bastião.
type Operacao func(ctx context.Context, origem string, conteudo []byte) ([]byte, error)

// Atender devolve o handler da rota /bastiao/v1/receber (passos 4, 5 e 6 do PLANO §3).
// Só aceita pacotes selados pelo Bastião para este serviço, válidos e nunca usados.
func (c *Cliente) Atender(ops map[string]Operacao) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			http.Error(w, `{"erro":"método"}`, http.StatusMethodNotAllowed)
			return
		}
		dados, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limiteResposta))
		if err != nil {
			http.Error(w, `{"erro":"pedido inválido"}`, http.StatusBadRequest)
			return
		}
		p, err := c.abridor.AbrirPacote(dados)
		if err != nil || p.Tipo != envelope.TipoPedido {
			http.Error(w, `{"erro":"recusado"}`, http.StatusForbidden)
			return
		}
		defer clear(p.Conteudo)

		status, saida := envelope.StatusOK, []byte(nil)
		if op, ok := ops[p.Operacao]; !ok {
			status, saida = envelope.StatusErro, []byte("operação não atendida")
		} else if res, err := op(r.Context(), p.Origem, p.Conteudo); err != nil {
			var publico *Erro
			status, saida = envelope.StatusErro, []byte("erro interno")
			if errors.As(err, &publico) {
				saida = []byte(publico.Mensagem)
			}
		} else {
			saida = res
		}

		env, err := c.fecharParaBastiao(corpoResponder{Ref: p.ID, Status: status, Conteudo: saida})
		if err != nil {
			http.Error(w, `{"erro":"interno"}`, http.StatusInternalServerError)
			return
		}
		bruto, err := c.postar(r.Context(), c.url+"/v1/responder", env)
		if err != nil {
			http.Error(w, `{"erro":"bastião indisponível"}`, http.StatusBadGateway)
			return
		}
		ab, err := c.abridor.Abrir(bruto)
		if err != nil || ab.De != envelope.NomeBastiao {
			http.Error(w, `{"erro":"bastião não confere"}`, http.StatusBadGateway)
			return
		}
		var rr respostaResponder
		if err := envelope.DecodificarCorpo(ab.Corpo, &rr); err != nil {
			http.Error(w, `{"erro":"bastião não confere"}`, http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rr.Pacote)
	})
}
