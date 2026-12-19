// Teste de integração em processo: Bastião real (núcleo + API + SQLite) e serviços reais usando o
// SDK, ligados por HTTP local. Cobre o fluxo do PLANO §3 e cada conferência do §3.3 e do §5.
package integracao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bastiao/internal/api"
	"bastiao/internal/auditoria"
	"bastiao/internal/chaves"
	"bastiao/internal/nucleo"
	"bastiao/internal/registro"
	"bastiao/internal/store"
	"bastiao/pkg/cliente"
	"bastiao/pkg/envelope"
	"bastiao/pkg/identidade"
)

// gravador guarda todos os bytes que passam pelo HTTP (pedido e resposta) de um cliente.
type gravador struct {
	mu    sync.Mutex
	bytes bytes.Buffer
	base  http.RoundTripper
}

func (g *gravador) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		g.anotar(b)
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	resp, err := g.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	g.anotar(b)
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp, nil
}

func (g *gravador) anotar(b []byte) {
	g.mu.Lock()
	g.bytes.Write(b)
	g.mu.Unlock()
}

func (g *gravador) contem(s string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return bytes.Contains(bytes.ToLower(g.bytes.Bytes()), bytes.ToLower([]byte(s)))
}

type bastiao struct {
	url    string
	reg    *registro.Registro
	chaves *chaves.Chaves
	aud    *auditoria.Auditoria
	ctx    context.Context
}

func subirBastiao(t *testing.T) *bastiao { t.Helper(); return subirBastiaoCom(t, nucleo.Opcoes{}) }

func subirBastiaoCom(t *testing.T, op nucleo.Opcoes) *bastiao {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Abrir(ctx, filepath.Join(dir, "dados"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dirChaves := filepath.Join(dir, "chaves")
	if err := os.Mkdir(dirChaves, 0o700); err != nil {
		t.Fatal(err)
	}
	ch, _, err := chaves.Carregar(dirChaves)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg, aud := registro.Novo(db), auditoria.Nova(db)
	s := httptest.NewServer(api.Handler(nucleo.Novo(reg, ch, aud, log, op), log))
	t.Cleanup(s.Close)
	return &bastiao{url: s.URL, reg: reg, chaves: ch, aud: aud, ctx: ctx}
}

func (b *bastiao) publicas() string {
	m := b.chaves.Publicas()
	lista := []string{m["atual"]}
	for _, k := range []string{"proxima", "anterior"} {
		if m[k] != "" {
			lista = append(lista, m[k])
		}
	}
	return strings.Join(lista, ",")
}

type servico struct {
	nome    string
	chave   string
	cli     *cliente.Cliente
	url     string
	grav    *gravador
	mu      sync.Mutex
	pacotes [][]byte            // pacotes que chegaram em /bastiao/v1/receber
	antes   func(pacote []byte) // gancho de teste, roda antes de atender
}

var operacoes = map[string]cliente.Operacao{
	"maiusculas": func(_ context.Context, _ string, c []byte) ([]byte, error) { return bytes.ToUpper(c), nil },
	"quem":       func(_ context.Context, origem string, _ []byte) ([]byte, error) { return []byte(origem), nil },
	"falhar": func(context.Context, string, []byte) ([]byte, error) {
		return nil, &cliente.Erro{Mensagem: "falha pedida"}
	},
	"quebrar": func(context.Context, string, []byte) ([]byte, error) { return nil, errors.New("segredo interno") },
}

func novoServico(t *testing.T, b *bastiao, nome string, cadastrar bool) *servico {
	t.Helper()
	s := &servico{nome: nome, chave: filepath.Join(t.TempDir(), "chave"), grav: &gravador{base: http.DefaultTransport}}
	s.conectar(t, b, s.chave, b.publicas())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corpo, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.pacotes = append(s.pacotes, corpo)
		antes, cli := s.antes, s.cli
		s.mu.Unlock()
		if antes != nil {
			antes(corpo)
		}
		r.Body = io.NopCloser(bytes.NewReader(corpo))
		cli.Atender(operacoes).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	if cadastrar {
		if err := b.reg.Cadastrar(b.ctx, nome, srv.URL, s.cli.Publica()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// conectar (re)cria o cliente do serviço com as chaves informadas.
func (s *servico) conectar(t *testing.T, b *bastiao, chavePrivada, chaveBastiao string) {
	t.Helper()
	cli, err := cliente.Novo(cliente.Config{
		Nome: s.nome, URL: b.url, ChaveBastiao: chaveBastiao, GerarChave: true,
		ChavePrivada: chavePrivada,
		HTTP:         &http.Client{Transport: s.grav, Timeout: 10 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.cli = cli
	s.mu.Unlock()
}

func (s *servico) privada(t *testing.T) identidade.Privada {
	t.Helper()
	p, err := identidade.LerPrivada(s.chave)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (b *bastiao) liberar(t *testing.T, origem, destino, op string) {
	t.Helper()
	if err := b.reg.DeclararOperacao(b.ctx, destino, op, time.Minute, 64); err != nil {
		t.Fatal(err)
	}
	if err := b.reg.Conceder(b.ctx, origem, destino, op); err != nil {
		t.Fatal(err)
	}
}

func cenario(t *testing.T) (*bastiao, *servico, *servico) {
	t.Helper()
	b := subirBastiao(t)
	a := novoServico(t, b, "servico-a", true)
	sb := novoServico(t, b, "servico-b", true)
	for _, op := range []string{"maiusculas", "quem", "falhar", "quebrar"} {
		b.liberar(t, "servico-a", "servico-b", op)
	}
	return b, a, sb
}

// envelopeParaBastiao fecha um envelope do serviço para o Bastião com a chave do serviço.
func envelopeParaBastiao(t *testing.T, b *bastiao, s *servico, corpo any) []byte {
	t.Helper()
	priv := s.privada(t)
	pubB, _ := identidade.LerPublica(b.chaves.Publicas()["atual"])
	dados, _, err := envelope.Fechar(s.nome, envelope.NomeBastiao, corpo, &priv, &pubB, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return dados
}

func postar(t *testing.T, url string, dados []byte) int {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewReader(dados))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

var ctx = context.Background()

func TestFluxoCompleto(t *testing.T) {
	b, a, sb := cenario(t)
	resp, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("mensagem-secreta-123"))
	if err != nil {
		t.Fatal(err)
	}
	if string(resp) != "MENSAGEM-SECRETA-123" {
		t.Fatalf("resposta = %q", resp)
	}
	// nada em claro em nenhum trecho (A↔Bastião, A↔B, B↔Bastião)
	for _, s := range []*servico{a, sb} {
		if s.grav.contem("mensagem-secreta-123") || s.grav.contem("maiusculas") {
			t.Fatalf("conteúdo ou operação em claro no tráfego de %s", s.nome)
		}
	}
	// B sabe quem pediu porque o Bastião escreveu no pacote
	if quem, err := a.cli.Pedir(ctx, "servico-b", "quem", nil); err != nil || string(quem) != "servico-a" {
		t.Fatalf("origem = %q, err = %v", quem, err)
	}
	if n, err := b.aud.Verificar(b.ctx); err != nil || n < 4 {
		t.Fatalf("auditoria: n=%d err=%v", n, err)
	}
}

func TestSemPermissao(t *testing.T) {
	_, a, sb := cenario(t)
	if _, err := sb.cli.Pedir(ctx, "servico-a", "maiusculas", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("sentido inverso sem permissão: %v", err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "nao-declarada", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("operação não declarada: %v", err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-x", "maiusculas", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("destino inexistente: %v", err)
	}
}

func TestLimiteDaOperacao(t *testing.T) {
	_, a, _ := cenario(t)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", bytes.Repeat([]byte("a"), 65)); err == nil {
		t.Fatal("aceitou conteúdo acima do limite da operação")
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", bytes.Repeat([]byte("a"), 64)); err != nil {
		t.Fatalf("conteúdo no limite: %v", err)
	}
}

func TestErrosDaOperacao(t *testing.T) {
	_, a, _ := cenario(t)
	_, err := a.cli.Pedir(ctx, "servico-b", "falhar", nil)
	var remoto *cliente.ErroRemoto
	if !errors.As(err, &remoto) || remoto.Mensagem != "falha pedida" {
		t.Fatalf("erro público: %v", err)
	}
	_, err = a.cli.Pedir(ctx, "servico-b", "quebrar", nil)
	if !errors.As(err, &remoto) || remoto.Mensagem != "erro interno" || strings.Contains(err.Error(), "segredo") {
		t.Fatalf("erro interno vazou: %v", err)
	}
}

func TestReenvioDoPacoteAoDestino(t *testing.T) {
	_, a, sb := cenario(t)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("x")); err != nil {
		t.Fatal(err)
	}
	sb.mu.Lock()
	capturado := sb.pacotes[0]
	sb.mu.Unlock()
	if st := postar(t, sb.url+cliente.RotaReceber, capturado); st != http.StatusForbidden {
		t.Fatalf("pacote reenviado aceito: %d", st)
	}
}

// desviador manda para outro endereço o que iria para /bastiao/v1/receber.
type desviador struct {
	alvo    string
	desviou bool
}

func (d *desviador) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, cliente.RotaReceber) {
		alvo, _ := url.Parse(d.alvo)
		novo := r.Clone(r.Context())
		u := *r.URL
		u.Host = alvo.Host
		novo.URL, novo.Host, d.desviou = &u, alvo.Host, true
		return http.DefaultTransport.RoundTrip(novo)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestPacoteEntregueAOutroServico(t *testing.T) {
	b, a, _ := cenario(t)
	c := novoServico(t, b, "servico-c", true)
	desvio := &desviador{alvo: c.url}
	a.grav.base = desvio
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("x")); err == nil {
		t.Fatal("C atendeu pacote feito para B")
	}
	if !desvio.desviou {
		t.Fatal("o teste não desviou nada")
	}
}

func TestRespostaForjada(t *testing.T) {
	b, a, sb := cenario(t)
	c := novoServico(t, b, "servico-c", true)

	// resposta a um pedido que não existe
	env := envelopeParaBastiao(t, b, sb, map[string]any{"ref": envelope.NovoID(), "status": "ok", "conteudo": []byte("x")})
	if st := postar(t, b.url+"/v1/responder", env); st != http.StatusForbidden {
		t.Fatalf("resposta sem pedido: %d", st)
	}

	// C tenta responder um pedido real de A para B (com o id certo): recusado, e não consome
	var tentativa int
	sb.antes = func(pacote []byte) {
		ab := &envelope.Abridor{Eu: "servico-b", Minhas: []identidade.Privada{sb.privada(t)},
			ChavesDe: func(string) ([]identidade.Publica, error) {
				p, _ := identidade.LerPublica(b.chaves.Publicas()["atual"])
				return []identidade.Publica{p}, nil
			}}
		p, err := ab.AbrirPacote(pacote)
		if err != nil {
			t.Errorf("abrir pacote no teste: %v", err)
			return
		}
		env := envelopeParaBastiao(t, b, c, map[string]any{"ref": p.ID, "status": "ok", "conteudo": []byte("forjada")})
		tentativa = postar(t, b.url+"/v1/responder", env)
	}
	resp, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("verdadeira"))
	if tentativa != http.StatusForbidden {
		t.Fatalf("C respondeu pedido de B: %d", tentativa)
	}
	if err != nil || string(resp) != "VERDADEIRA" {
		t.Fatalf("resposta real depois da tentativa: %q, %v", resp, err)
	}
}

func TestChaveNaoCadastrada(t *testing.T) {
	b, _, _ := cenario(t)
	// intruso usa o nome de servico-a com outra chave
	intruso := novoServico(t, b, "servico-a", false)
	if _, err := intruso.cli.Pedir(ctx, "servico-b", "maiusculas", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("chave não cadastrada: %v", err)
	}
}

func TestBastiaoFalso(t *testing.T) {
	b, a, _ := cenario(t)
	falso := subirBastiao(t) // outro Bastião, outras chaves
	// A aponta para o falso mas mantém fixada a pública do verdadeiro
	a.cli2(t, b, falso.url)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err == nil {
		t.Fatal("conversou com Bastião falso")
	}
}

func (s *servico) cli2(t *testing.T, verdadeiro *bastiao, urlFalsa string) {
	t.Helper()
	cli, err := cliente.Novo(cliente.Config{Nome: s.nome, URL: urlFalsa, ChaveBastiao: verdadeiro.publicas(), ChavePrivada: s.chave})
	if err != nil {
		t.Fatal(err)
	}
	s.cli = cli
}

func TestRevogacaoNaHora(t *testing.T) {
	b, a, _ := cenario(t)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatal(err)
	}
	inicio := time.Now()
	if err := b.reg.RevogarServico(b.ctx, "servico-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("serviço revogado ainda pede: %v", err)
	}
	if d := time.Since(inicio); d > time.Second {
		t.Fatalf("revogação levou %s", d)
	}
}

func TestTrocaDeChaveDoBastiao(t *testing.T) {
	b, a, sb := cenario(t)
	nova, err := b.chaves.Preparar()
	if err != nil {
		t.Fatal(err)
	}
	// serviços passam a aceitar as duas
	ambas := b.publicas()
	a.conectar(t, b, a.chave, ambas)
	sb.conectar(t, b, sb.chave, ambas)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatalf("depois de preparar: %v", err)
	}
	if err := b.chaves.Promover(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatalf("depois de promover: %v", err)
	}
	// serviço que só conhece a antiga não aceita mais o que o Bastião sela
	velha := strings.Split(ambas, ",")[0]
	a.conectar(t, b, a.chave, velha)
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err == nil {
		t.Fatal("aceitou resposta selada com chave que ele não conhece")
	}
	// só a nova: funciona, inclusive depois de descartar a anterior
	a.conectar(t, b, a.chave, nova.String())
	sb.conectar(t, b, sb.chave, nova.String())
	if err := b.chaves.Descartar(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatalf("só com a nova: %v", err)
	}
}

func TestTrocaDeChaveDoServico(t *testing.T) {
	b, a, sb := cenario(t)
	// B ganha uma chave nova e passa a carregar as duas (a antiga ainda sela)
	novaB := filepath.Join(t.TempDir(), "nova")
	_, pubNova, _, err := identidade.Garantir(novaB)
	if err != nil {
		t.Fatal(err)
	}
	sb.conectar(t, b, sb.chave+","+novaB, b.publicas())
	// o Bastião passa a selar para a mais nova
	if err := b.reg.AdicionarChave(b.ctx, "servico-b", pubNova); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatalf("durante a troca: %v", err)
	}
	// B passa a selar com a nova; a antiga é revogada
	sb.conectar(t, b, novaB, b.publicas())
	privVelha := sb.privada(t)
	velha, _ := privVelha.Publica()
	if err := b.reg.RevogarChave(b.ctx, "servico-b", velha.Impressao()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", nil); err != nil {
		t.Fatalf("depois da troca: %v", err)
	}
	// quem ainda usa a chave antiga é recusado
	velho := novoServico(t, b, "servico-b", false)
	velho.conectar(t, b, sb.chave, b.publicas())
	if _, err := velho.cli.Pedir(ctx, "servico-a", "maiusculas", nil); !errors.Is(err, cliente.ErrRecusado) {
		t.Fatalf("chave revogada ainda vale: %v", err)
	}
}

func TestReenvioAoBastiao(t *testing.T) {
	b, a, _ := cenario(t)
	env := envelopeParaBastiao(t, b, a, map[string]any{"para": "servico-b", "operacao": "maiusculas", "conteudo": []byte("x")})
	if st := postar(t, b.url+"/v1/cifrar", env); st != http.StatusOK {
		t.Fatalf("primeiro envio: %d", st)
	}
	if st := postar(t, b.url+"/v1/cifrar", env); st != http.StatusForbidden {
		t.Fatalf("envelope reenviado ao Bastião: %d", st)
	}
}

// Limite por serviço autenticado (PLANO §7): passou da rajada, o Bastião recusa sem cifrar nada,
// e um serviço não gasta o limite do outro.
func TestLimiteDeTaxaDoServico(t *testing.T) {
	b := subirBastiaoCom(t, nucleo.Opcoes{Taxa: 0.001, Rajada: 3})
	a := novoServico(t, b, "servico-a", true)
	sb := novoServico(t, b, "servico-b", true)
	sc := novoServico(t, b, "servico-c", true)
	b.liberar(t, "servico-a", "servico-b", "maiusculas")
	if err := b.reg.Conceder(b.ctx, "servico-c", "servico-b", "maiusculas"); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("x")); err != nil {
			t.Fatalf("pedido %d dentro da rajada: %v", i+1, err)
		}
	}
	if _, err := a.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("x")); !errors.Is(err, cliente.ErrLimite) {
		t.Fatalf("passou da rajada e não recusou com ErrLimite: %v", err)
	}
	if _, err := sc.cli.Pedir(ctx, "servico-b", "maiusculas", []byte("x")); err != nil {
		t.Fatalf("servico-c pagou pelo limite do servico-a: %v", err)
	}
	// o servico-b já respondeu 4 vezes (mais que a rajada) e segue respondendo: resposta certa não gasta
	// limite. Mas resposta inválida gasta, e quem insiste passa a levar 429.
	codigos := []int{}
	for range 5 {
		lixo := envelopeParaBastiao(t, b, sb, map[string]any{"ref": envelope.NovoID(), "status": envelope.StatusOK, "conteudo": []byte("x")})
		codigos = append(codigos, postar(t, b.url+"/v1/responder", lixo))
	}
	if fmt.Sprint(codigos) != "[403 403 403 429 429]" {
		t.Fatalf("respostas inválidas em sequência: %v", codigos)
	}
}
