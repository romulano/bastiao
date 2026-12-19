# PLANO — Bastião: cofre de cifra entre serviços

> Andamento das fases no §15.
> Os exemplos usam **serviçoA** (quem pede) e **serviçoB** (quem atende). O Bastião atende
> **N serviços**; qualquer um pode fazer qualquer um dos papéis, conforme as permissões.

## Decisões do dono (18/12/2026)

| # | decisão |
|---|---|
| D1 | **Go**, binário único (`bastiao`) |
| D2 | **Tudo roda em Docker**: build, testes, verificação e execução |
| D3 | **Nada exposto**: nenhuma porta publicada no host; os serviços falam com o Bastião **só pela rede do Docker** |
| D4 | **Isolado para reduzir superfície de ataque**: rede interna sem internet, container endurecido, sem painel web |
| D5 | **Nome: Bastião** |
| D6 | **Uma rede só: `bastiao_net`**, tanto para serviço ↔ Bastião quanto para serviço ↔ serviço |
| D7 | **Cada serviço tem um par de chaves**: guarda a própria privada e conhece só a **pública do Bastião** |
| D8 | **Nenhum serviço tem chave de outro serviço**, nem a pública. Só o Bastião conhece as públicas de todos |
| D9 | **O Bastião só cifra, decifra e confere permissão.** Ele não transporta o tráfego entre serviços e **nunca chama ninguém**: só responde |
| D10 | **Nada trafega em texto puro**: cada trecho vai cifrado só para quem recebe |
| D11 | **Sem token separado.** O pacote que o Bastião sela leva `id` e validade de 60 s; quem recebe confere sozinho |
| D12 | **Nomes genéricos** (serviçoA, serviçoB, serviço N) em toda a documentação |

## 0. O que é

O Bastião é um **cofre de cifra**. Um serviço que quer falar com outro entrega a mensagem ao
Bastião, cifrada para ele. O Bastião confere se o pedido é permitido, cifra a mensagem para o
destinatário e devolve. O próprio serviço leva o pacote até o destinatário. Na resposta, o caminho
é o mesmo, invertido.

```mermaid
flowchart TB
    internet(["Internet"])
    host(["Host Docker<br/>nenhuma porta publicada"])

    subgraph net["rede bastiao_net — internal: true"]
        direction TB
        bastiao["🛡️ Bastião<br/>só responde"]
        a["serviçoA"]
        b["serviçoB"]
        n["serviço N"]
    end

    a -- "1. cifrar para B" --> bastiao
    a == "2. pacote cifrado para B" ==> b
    b -- "3. cifrar resposta para A" --> bastiao
    n -. "futuro" .-> bastiao

    internet x--x net
    host x--x net

    classDef bloqueado fill:#fdd,stroke:#c00,color:#600
    classDef central fill:#1f3b5c,stroke:#0d1f33,color:#fff
    classDef futuro stroke-dasharray: 5 5
    class internet,host bloqueado
    class bastiao central
    class n futuro
```

Todas as setas partem dos serviços. O Bastião não abre conexão com ninguém.

## 1. Chaves

### 1.1 Quem guarda o quê

| quem | chave privada | conhece a pública de |
|---|---|---|
| Bastião | a dele (volume `chaves`, 0600) | todos os serviços cadastrados |
| serviçoA | a dele (volume próprio, 0600) | **só o Bastião** |
| serviçoB | a dele (volume próprio, 0600) | **só o Bastião** |

```mermaid
flowchart LR
    subgraph A["serviçoA"]
        apriv["🔒 privada do serviçoA"]
        afix["🔑 pública do Bastião"]
    end
    subgraph BA["Bastião"]
        bcad["🔑 públicas de todos os serviços"]
        bpriv["🔒 privada do Bastião"]
    end
    subgraph B["serviçoB"]
        bpriv2["🔒 privada do serviçoB"]
        bfix["🔑 pública do Bastião"]
    end

    apriv -. "pública cadastrada" .-> bcad
    bpriv2 -. "pública cadastrada" .-> bcad
    bpriv -. "pública configurada" .-> afix
    bpriv -. "pública configurada" .-> bfix
```

- **Um par por participante**, X25519, usado com **NaCl `box`** (X25519 + XSalsa20-Poly1305,
  `golang.org/x/crypto/nacl/box`). Um `box` faz duas coisas de uma vez: **esconde** (só o
  destinatário abre) e **autentica** (o destinatário sabe que veio do remetente).
- A chave pública circula como texto: `bastiao1:<32 bytes em base64url>`.
- A chave privada **nunca** sai de quem é dono: não passa pelo Bastião, nem por log, nem pelo banco.

### 1.2 Ciclo de vida

- **Gerar**: `bastiao chave gerar --saida /dados/bastiao`, rodando dentro do container do serviço,
  cria a privada (0600) e imprime a pública.
- **Cadastrar**: `docker exec bastiao /bastiao servico cadastrar servico-a --chave <pública> --endereco http://servico-a:8080`.
- **Trocar a chave de um serviço**: cadastrar a nova com período de sobreposição (as duas valem
  até a antiga ser removida).
- **Revogar**: remover o serviço ou a chave. O Bastião passa a recusar na hora os pedidos dele e
  as respostas para ele.
- **Chave do Bastião**: gerada no primeiro start (`bastiao iniciar`). A pública é impressa para ir à
  configuração dos serviços. Na troca, os serviços aceitam a atual e a próxima durante a transição.

## 2. Formatos

### 2.1 Envelope (todo trecho serviço ↔ Bastião)

```mermaid
flowchart LR
    subgraph env["Envelope"]
        direction TB
        cab["Cabeçalho aberto<br/>versão · de · para · nonce"]
        subgraph cif["box: cifrado para 'para', autenticado por 'de'"]
            dentro["de · para · id · horário<br/>+ corpo da mensagem"]
        end
    end
```

- O cabeçalho aberto diz só **quem fala com quem**, para o Bastião saber qual chave usar.
- Dentro do `box` vão de novo `de` e `para`, mais `id` (128 bits aleatórios) e `horário`. Quem abre
  confere que os de dentro são iguais aos de fora, para que trocar o cabeçalho não funcione.
- `nonce` de 24 bytes aleatórios (`crypto/rand`) a cada envelope.
- Quem recebe recusa `horário` fora de ±30 s e `id` já visto (memória de 2 min).

### 2.2 Pacote (o que o serviço leva ao outro serviço)

O pacote é um envelope **do Bastião para o destinatário**, com este corpo:

| campo | conteúdo |
|---|---|
| `tipo` | `pedido` ou `resposta` |
| `origem`, `destino` | nomes dos serviços |
| `operacao` | o que foi pedido |
| `id` | 128 bits aleatórios, único |
| `ref` | em `resposta`: o `id` do pedido |
| `emitido`, `expira` | expira 60 s depois de emitido |
| `status` | em `resposta`: `ok` ou `erro` |
| `conteudo` | a mensagem em si |

Quem leva o pacote **não consegue ler nem alterar** o que está dentro. Quem recebe sabe que foi o
Bastião quem selou, porque só ele (com a privada dele) consegue fechar um `box` que abre com a
pública do Bastião.

## 3. Fluxo completo

```mermaid
sequenceDiagram
    participant A as serviçoA
    participant BA as Bastião
    participant B as serviçoB

    rect rgb(235, 245, 255)
    Note over A,B: IDA — pedido
    A->>BA: 1. /v1/cifrar — envelope A→Bastião {para: B, operação, conteúdo}
    BA->>BA: 2. abre, confere que veio de A e a permissão A → B → operação
    BA->>BA: monta o pacote {pedido, origem A, id, expira 60 s, conteúdo} e cifra para B
    BA-->>A: envelope Bastião→A {pacote, id, endereço de B}
    A->>B: 3. /bastiao/v1/receber — pacote (A não consegue abrir)
    B->>B: 4. abre com a própria privada: selo do Bastião? dentro dos 60 s? id novo?
    B->>B: executa a operação
    end

    rect rgb(240, 255, 240)
    Note over A,B: VOLTA — resposta
    B->>BA: 5. /v1/responder — envelope B→Bastião {ref: id, status, conteúdo}
    BA->>BA: 6. o id foi um pedido de A para B ainda sem resposta?
    BA->>BA: monta o pacote {resposta, origem B, ref, expira 60 s, conteúdo} e cifra para A
    BA-->>B: envelope Bastião→B {pacote}
    B-->>A: 7. resposta HTTP do passo 3 — pacote (B não consegue abrir)
    A->>A: 8. abre: selo do Bastião? ref é o meu id? origem é B? dentro dos 60 s?
    end
```

### 3.1 Ida

1. **serviçoA → Bastião** (`POST /v1/cifrar`): envelope cifrado para o Bastião com: para quem (B), a
   operação e o conteúdo.
2. **Bastião** abre com a própria privada e a pública de A (isso prova que veio de A), confere a
   permissão A → B → operação e monta o **pacote de pedido** cifrado para B. Guarda em memória
   `id → {origem A, destino B, operação, emitido}`. Devolve a A, cifrado para A: o pacote, o `id` e
   o endereço de B.
3. **serviçoA → serviçoB** (`POST /bastiao/v1/receber`): entrega o pacote. A não consegue abrir.
4. **serviçoB** abre com a própria privada e a pública do Bastião e confere:
   - o selo é do Bastião;
   - `destino` = ele mesmo;
   - não venceu (60 s);
   - o `id` ainda não foi usado.

   Depois executa a operação. Ele sabe que quem pediu foi A porque o Bastião escreveu isso dentro
   do pacote.

### 3.2 Volta

5. **serviçoB → Bastião** (`POST /v1/responder`): envelope cifrado para o Bastião com: `ref` (o `id`
   do pedido), `status` e o conteúdo da resposta.
6. **Bastião** confere que esse `id` foi um pedido de A para **B** (quem está respondendo), ainda sem
   resposta e dentro da janela de resposta. Monta o **pacote de resposta** cifrado para A, marca o
   pedido como respondido e devolve o pacote a B, cifrado para B.
7. **serviçoB → serviçoA**: devolve o pacote como resposta HTTP da chamada do passo 3.
8. **serviçoA** abre e confere: selo do Bastião, `ref` = o `id` que ele recebeu no passo 2,
   `origem` = B, não venceu. Só então usa o conteúdo.

São **3 chamadas** por pedido com resposta. O Bastião participa de 2 e só responde.

### 3.3 Por que cada conferência existe

| conferência | impede |
|---|---|
| `box` em todo trecho | ler o conteúdo no caminho |
| autenticação do `box` (remetente) | alguém se passar por um serviço diante do Bastião, ou pelo Bastião diante de um serviço |
| `de`/`para` repetidos dentro do `box` | trocar o cabeçalho aberto |
| `horário` + `id` no envelope | reenviar ao Bastião um envelope capturado |
| `id` de uso único no pacote | o destinatário executar o mesmo pacote duas vezes |
| validade de 60 s no pacote | usar um pacote antigo |
| `destino` dentro do pacote | entregar a um serviço um pacote feito para outro |
| Bastião confere `ref` → pedido de A para B | resposta forjada, resposta de quem não foi chamado, ou duas respostas |
| A confere `ref` = seu `id` | aceitar a resposta de outro pedido |

### 3.4 Estado de um pedido no Bastião

```mermaid
stateDiagram-v2
    [*] --> Pendente: /v1/cifrar aceito
    Pendente --> Respondido: /v1/responder pelo destino certo
    Pendente --> Expirado: janela de resposta passou
    Pendente --> Cancelado: serviço origem ou destino revogado
    Respondido --> [*]: apagado da memória
    Expirado --> [*]: apagado pela varredura
    Cancelado --> [*]: apagado da memória
```

A janela de resposta é configurável por operação (padrão 5 min). Os pedidos pendentes ficam só em
memória. Se o Bastião reiniciar, os pedidos em andamento falham e o serviçoA repete.

## 4. Permissões

- Matriz `origem → destino → operação`, **negação por padrão**.
- Cada destino declara seu **catálogo de operações**, e só operação do catálogo pode ser concedida.
- A **resposta não precisa de permissão própria**: só existe como resposta a um pedido pendente, do
  destino certo, uma vez.

## 5. Modelo de ameaça

| ameaça | defesa |
|---|---|
| Acesso a partir do host ou da internet | Nenhuma porta publicada; rede `internal: true` sem rota de saída nem de entrada externa |
| Container intruso na `bastiao_net` | Não tem chave cadastrada: o Bastião não abre o envelope dele, e nenhum serviço aceita algo que não tenha o selo do Bastião |
| Escuta do tráfego na rede | Todo conteúdo vai em `box`; só aparece quem fala com quem |
| Bastião falso | Os serviços fixam a pública do Bastião; um falso não consegue fechar nem abrir os `box` |
| Adulteração de mensagem ou pacote | `box` é cifra autenticada: um byte alterado faz a abertura falhar |
| Serviço lendo mensagem de outro | Cada pacote é cifrado para um destinatário só; nenhum serviço tem a chave de outro |
| Vazamento do banco do Bastião | O banco só tem chaves **públicas** e regras; conteúdo e pedidos nunca vão para disco |
| Vazamento por log | Log e auditoria registram só quem, para quem, operação, `id` e resultado; **nunca conteúdo** |
| Bastião comprometido por RCE | Imagem `scratch` sem shell, uid não-root, raiz só leitura, `cap_drop: ALL`, `no-new-privileges`, sem internet para exfiltrar, sem código para abrir conexões |
| **Limite aceito: Bastião vê o conteúdo** | Ele precisa decifrar para cifrar de novo. Mitigação: conteúdo só em memória, nunca persistido nem logado, buffer zerado após o uso |
| **Limite aceito: pacote capturado entregue antes** | Quem capture um pacote na rede pode entregá-lo ao destinatário antes do dono. Não lê nem altera nada; o destinatário executa uma vez só (`id`), e a resposta sai cifrada para o dono real. No pior caso, aquele pedido falha. Evolução possível no §13 |
| **Fora do modelo** | Quem é root no host Docker controla tudo (redes, volumes, `docker exec`). O host é a fronteira de confiança |

O item mais sensível é a **chave privada do Bastião**: quem a tiver abre tudo e se passa por ele.
Ela fica num volume próprio, 0600, montado só nele, e entra no backup cifrado.

## 6. Arquitetura em container

### 6.1 Bastião

```yaml
# compose.yaml (esboço)
name: bastiao
services:
  bastiao:
    image: bastiao:${BASTIAO_VERSAO:-dev}
    build: .
    command: ["servir"]
    user: "65532:65532"
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    tmpfs: ["/tmp:size=8m", "/run/bastiao:size=1m,mode=0700,uid=65532"]
    pids_limit: 64
    mem_limit: 256m
    init: true
    restart: unless-stopped
    # SEM "ports:" — de propósito
    networks:
      bastiao:
        aliases: [bastiao]
    volumes:
      - dados:/dados          # SQLite: serviços, chaves públicas, permissões, auditoria
      - chaves:/chaves        # chave privada do Bastião (0600)
    healthcheck:
      test: ["CMD", "/bastiao", "saude"]   # fala pelo socket unix, não pela rede
networks:
  bastiao:
    name: bastiao_net
    internal: true            # sem internet
    driver_opts:
      com.docker.network.bridge.gateway_mode_ipv4: isolated   # ponte sem IP no host
volumes:
  dados: {}
  chaves: {}
```

O arquivo real é o [compose.yaml](compose.yaml).

> **Achado da F0:** `internal: true` sozinho **não** isola do host. A ponte recebe um IP do lado
> do host, e o host alcança o container pelo IP dele (testado no Docker 29). O que resolve é
> `gateway_mode_ipv4=isolated`: a ponte fica sem IP, o host fica sem rota, e os containers da
> rede continuam se falando. O `make isolamento` confere isso a cada execução.

### 6.2 Serviços

Cada serviço ganha a `bastiao_net` como **rede externa extra**, sem mudar as redes que já usa:

```yaml
services:
  servico-a:
    networks: [padrao, bastiao]
    environment:
      BASTIAO_URL: http://bastiao:8080
      BASTIAO_CHAVE_PUBLICA: "bastiao1:<pública do Bastião>"
      BASTIAO_CHAVE_PRIVADA: /dados/bastiao/chave   # caminho, nunca o conteúdo
networks:
  bastiao:
    external: true
    name: bastiao_net
```

Todo serviço que atende pedidos expõe na `bastiao_net` uma rota só, `POST /bastiao/v1/receber`, que
aceita somente pacotes selados pelo Bastião.

Como tudo vai cifrado na própria mensagem, **não é preciso TLS** na `bastiao_net`.

### 6.3 Administração sem rede

Não existe API administrativa na rede. A CLI fala com o servidor por **socket unix** em
`/run/bastiao/admin.sock` (tmpfs, 0600, dono uid 65532), alcançável só com `docker exec`:

```
docker exec bastiao /bastiao servico cadastrar servico-a --chave <pública> --endereco http://servico-a:8080
docker exec bastiao /bastiao operacao declarar servico-b consultar --janela 5m
docker exec bastiao /bastiao permissao conceder servico-a servico-b consultar
docker exec bastiao /bastiao auditoria --ultimas 50
```

### 6.4 Imagem

- Build multi-estágio: `golang:1.27` → `scratch` (só o binário estático; nenhum arquivo do sistema).
- `CGO_ENABLED=0`, `-trimpath`, `-ldflags="-s -w"`, imagens base fixadas por **digest**.
- SQLite puro Go (`modernc.org/sqlite`), WAL.
- Nada de shell, curl ou gerenciador de pacotes na imagem final.
- Criptografia só com primitivas consolidadas (`nacl/box`, `crypto/rand`). Nada de algoritmo próprio.

## 7. API do Bastião (porta 8080 só na `bastiao_net`; todo corpo é envelope)

| rota | quem chama | dentro do envelope | devolve (envelope do Bastião para quem chamou) |
|---|---|---|---|
| `POST /v1/cifrar` | quem pede | `{para, operacao, conteudo}` | `{pacote, id, endereco_destino}` |
| `POST /v1/responder` | quem atendeu | `{ref, status, conteudo}` | `{pacote}` |

São duas rotas. Regras fixas:
- conteúdo limitado por operação (padrão 1 MiB, teto 2 MiB); envelope inteiro até 4 MiB (base64 + JSON);
- envelope que não abre recebe recusa genérica, sem motivo (o motivo vai só para a auditoria);
- campo desconhecido é recusado;
- timeouts de leitura, escrita e ociosidade;
- limite de taxa por serviço.

## 8. SDK Go (`pkg/cliente`)

Tudo do §3 fica escondido na biblioteca:

```go
c, _ := cliente.Novo(cliente.Config{
    Nome:         "servico-a",
    URL:          "http://bastiao:8080",
    ChavePrivada: "/dados/bastiao/chave",
    ChaveBastiao: os.Getenv("BASTIAO_CHAVE_PUBLICA"),
})

// quem pede: passos 1, 2, 3, 7 e 8; devolve a resposta já conferida e aberta
resp, err := c.Pedir(ctx, "servico-b", "consultar", conteudo)

// quem atende: passos 4, 5 e 6; o handler só recebe conteúdo conferido e a origem
mux.Handle("/bastiao/v1/receber", c.Atender(map[string]cliente.Operacao{
    "consultar": func(ctx context.Context, origem string, conteudo []byte) ([]byte, error) { ... },
}))
```

## 9. Dados

- **SQLite** (volume `dados`): `servicos` (nome, pública, endereço, válida_desde, revogado_em),
  `operacoes` (destino, nome, janela), `permissoes`, `auditoria` (encadeada por hash).
  Migrações embutidas no binário.
- **Só memória**: pedidos pendentes, `id`s já vistos e conteúdo.

## 10. Organização do repositório

| pasta | conteúdo |
|---|---|
| `cmd/bastiao` | binário único: `servir`, `iniciar`, `saude`, `chave gerar`, CLI admin |
| `cmd/exemplo` | servico-a e servico-b de demonstração (usados nos testes ponta a ponta) |
| `pkg/identidade` | par de chaves, formato da pública, arquivo 0600 |
| `pkg/envelope` | fechar/abrir envelope e pacote; usado pelo Bastião e pelo SDK |
| `pkg/cliente` | SDK: `Pedir`, `Atender` |
| `internal/config` | configuração só por ambiente |
| `internal/store` | SQLite + migrações |
| `internal/pendentes` | pedidos em memória, uso único, varredura |
| `internal/registro` | serviços, chaves, matriz de permissões, catálogo, janela |
| `internal/nucleo` | as duas operações do Bastião (cifrar, responder) |
| `internal/chaves` | chave do Bastião e sua troca |
| `internal/backup` | backup cifrado com senha |
| `internal/api` | as duas rotas |
| `internal/admin` | socket unix e comandos |
| `internal/auditoria` | registro encadeado |
| `internal/limite` | limite de taxa |
| `docs/SEGURANCA.md` | checklist regra → onde → como foi conferido |
| `docs/INTEGRACAO.md` | guia para ligar um serviço (SDK Go ou protocolo para outras linguagens) |

Backup: `bastiao backup` gera um arquivo do banco + chave privada do Bastião cifrado com senha,
para guardar fora do Docker.

## 11. Fases (cada uma com critério de saída medível)

| fase | entrega | critério de saída |
|---|---|---|
| **F0 Fundação** | go.mod, Dockerfile `scratch`, compose com rede interna, Makefile (`verificar` = gofmt + vet + staticcheck + `go test -race` + govulncheck, tudo em container), config, store, socket admin, `saude` | `make subir` sobe sem porta no host; do host `curl` não alcança; de dentro do container não há internet; container de teste na `bastiao_net` alcança a porta |
| **F1 Núcleo de cifra** | `identidade` e `envelope` (envelope e pacote): lógica pura, sem rede | testes: só o destinatário abre; um byte alterado em qualquer lugar é recusado; cabeçalho trocado é recusado; `id` repetido é recusado; pacote vencido é recusado; pacote para outro destino é recusado; pacote não selado pelo Bastião é recusado |
| **F2 Bastião** | `/v1/cifrar`, `/v1/responder`, pendentes, permissões, CLI de cadastro | testes: serviço não cadastrado é recusado; operação não concedida é recusada; resposta sem pedido, de quem não foi chamado ou repetida é recusada; pedido vence pela janela |
| **F3 SDK + exemplo** | `pkg/cliente` com `Pedir` e `Atender`; `cmd/exemplo` com servico-a e servico-b no compose de teste | ida e volta funcionando ponta a ponta; `tcpdump` na `bastiao_net` não mostra conteúdo em claro; servico-a não tem nenhuma chave do servico-b |
| **F4 Endurecimento** | limite de taxa, auditoria encadeada, fuzz no abridor de envelope, `docs/SEGURANCA.md` | cada linha do §3.3 e do §5 tem teste; `gosec` e govulncheck limpos; fuzz 10 min sem achado |
| **F5 Primeiro serviço real** | integrar o primeiro serviço do ecossistema pelo SDK | um pedido real faz ida e volta; replay é recusado |
| **F6 Operação** | troca de chave de serviço e do Bastião com sobreposição, revogação, backup/restauração cifrados | revogar um serviço corta o acesso em < 1 s; restaurar o backup num Bastião novo mantém os serviços funcionando |

## 12. Riscos

| risco | tratamento |
|---|---|
| Ponto único de falha: Bastião fora = nenhum serviço conversa | Falha fechada (é o desejado); start rápido; SDK com retentativa curta |
| Bastião vê o conteúdo decifrado | Limite aceito (§5); só memória; isolamento máximo do container |
| Todo conteúdo passa duas vezes pelo Bastião (ida e volta) | Limite de tamanho por operação; o Bastião é leve. Conteúdo grande no §13 |
| Operação demorada segura a chamada do passo 3 aberta | Janela de resposta configurável; modo assíncrono no §13 |
| Vazamento da chave privada do Bastião | Volume próprio 0600; troca de chave documentada; auditoria |
| Perda da chave privada do Bastião | Backup cifrado; sem backup, gera chave nova e atualiza a pública em todos os serviços |
| Perda da chave de um serviço | Gera par novo e recadastra |
| Host Docker comprometido | Fora do modelo; documentar |

## 13. Evolução futura (fora do sistema base)

Tudo passa pelo envelope, então dá para acrescentar estes itens sem refazer a base:

| evolução | resolve |
|---|---|
| Destinatário confirma o pacote no Bastião antes de executar (uso único central) | o "pacote capturado entregue antes" (§5) |
| Assinatura Ed25519 separada da cifra | prova verificável por terceiros (auditoria externa) |
| Conteúdo grande: o Bastião sela só uma chave de sessão e o arquivo vai cifrado direto entre serviços | limite de 1 MiB |
| Modo assíncrono: serviçoB entrega a resposta depois, por outra chamada | operações longas |
| Mais de uma instância do Bastião | alta disponibilidade |

Desenhos avaliados e deixados de lado em 18/12/2026: CA com mTLS, segredo compartilhado, token
opaco, e o Bastião como intermediário que chama o destinatário.

## 14. Questões em aberto

| # | questão | proposta |
|---|---|---|
| Q1 | Como os serviços importam o SDK | módulo Go em repositório git próprio (`replace` local no início) |
| Q2 | Quem informa o endereço do destinatário: o Bastião ou a configuração do serviço | o Bastião (vem no passo 2), para o serviço não precisar saber nada dos outros |

## 15. Andamento

### F0 — Fundação: **concluída em 18/12/2026**

- Binário `bastiao` com `servir`, `saude`, `estado` e `versao`; config só por ambiente
  (`BASTIAO_ESCUTA`, `BASTIAO_DADOS`, `BASTIAO_CHAVES`, `BASTIAO_SOCKET`, `BASTIAO_LOG`).
- SQLite (WAL) com migração `0001_inicial.sql`: tabelas `servicos`, `chaves`, `operacoes`,
  `permissoes` e `auditoria`, com regras no próprio banco (nome de serviço, chave de 32 bytes,
  permissão só para operação do catálogo).
- Socket administrativo: pasta 0700 do próprio uid, socket 0600, uid de quem conecta conferido por
  `SO_PEERCRED`, pedido limitado a 64 KiB, campo desconhecido recusado.
- API HTTP sem rotas (404 genérico), com timeouts, cabeçalhos de segurança e corpo limitado a 1 MiB.
- Imagem `scratch` de ~16 MB, base fixada por digest; `compose.yaml` endurecido.
- `make verificar`: gofmt + vet + staticcheck + `go test -race` + govulncheck. Tudo passou.
- `make isolamento`: **27 de 27 conferências passaram.** Cada recusa de rede tem um controle
  positivo, para não passar sem provar nada.
- Logo do projeto em `img/` (`logo.svg` vetorial, `logo.png`, `favicon.png`).

### F1 — Núcleo de cifra: **concluída em 18/12/2026**

- `pkg/identidade` (X25519 via `crypto/ecdh`, `bastiao1:` em base64url, privada 0600 com `O_EXCL`)
  e `pkg/envelope` (envelope NaCl `box`, pacote com validade e uso único, JSON estrito).
- Todos os testes do critério passaram: só o destinatário abre, cada byte da cifra e do nonce
  alterado é recusado, cabeçalho trocado, `id` repetido, pacote vencido, pacote para outro destino
  e pacote não selado pelo Bastião são recusados.

### F2 — Bastião: **concluída em 18/12/2026**

- `/v1/cifrar` e `/v1/responder` (`internal/nucleo`, `internal/api`), pendentes em memória com
  janela por operação, registro de serviços, chaves, operações e permissões, e CLI completa pelo
  socket (`docker exec bastiao /bastiao ajuda`).
- Testes do critério: serviço não cadastrado, operação não concedida, resposta sem pedido, de quem
  não foi chamado ou repetida, e pedido vencido pela janela são todos recusados.

### F3 — SDK + exemplo: **concluída em 18/12/2026**

- `pkg/cliente` (`Pedir`, `Atender`, `ErrRecusado`, `ErrLimite`, `ErroRemoto`) e `cmd/exemplo`.
- `make e2e` (`scripts/teste-ponta-a-ponta.sh`): **49 de 49 conferências passaram**. Ida e volta
  em Docker; tcpdump nos namespaces do Bastião e do servico-b não mostra a mensagem nem o nome da
  operação, e um controle positivo prova que a escuta enxerga texto claro quando ele existe; o
  servico-a só tem a própria chave.

### F4 — Endurecimento: **concluída em 18/12/2026**

- Limite por IP antes da autenticação, limite por serviço depois, auditoria encadeada por SHA-256.
- `docs/SEGURANCA.md`: cada linha do §3.3 e do §5 tem o lugar no código e o teste que a prova.
- gosec v2.30.0, govulncheck e staticcheck limpos (o que o gosec apontou está em SEGURANCA §4).
- Achado e corrigido: a resposta do destino gastava o limite de taxa dele, então um serviço muito
  chamado travaria só respondendo. Agora só a resposta recusada gasta ficha.
- Fuzz: 10 min sem achado (detalhe abaixo).

### F5 — Primeiro serviço real: **pronta para integrar, aguardando a escolha do serviço**

- Este repositório não altera outros repositórios. O guia está em `docs/INTEGRACAO.md`: rede,
  SDK, cadastro, troca de chave, cuidados e protocolo para serviços fora de Go.
- Ponto de atenção registrado no guia: o uso único do pacote no destino é por processo; operações
  que mudam estado devem ser idempotentes (a solução central está no §13).

### F6 — Operação: **concluída em 18/12/2026**

- Troca da chave do Bastião (preparar → promover → descartar) e de serviço (chave-adicionar →
  chave-revogar) sem parar nada, testadas na integração e, a do Bastião, também no `make e2e`.
- Revogação: o pedido seguinte já é recusado (≈150 ms medidos no e2e, incluindo o `docker exec`;
  na integração, na hora). Os pendentes do serviço são cancelados.
- Backup cifrado (scrypt N=2^15 + secretbox, senha de no mínimo 12 caracteres): no e2e, os volumes
  são apagados, o backup é restaurado num Bastião novo e os serviços seguem funcionando sem mudar
  nada. Uma senha errada é recusada.

### Fuzz

- 18/12/2026, `make fuzz FUZZTIME=5m`, total de **10 min sem achado**:
  - `FuzzAbrir` (envelope e pacote): 8,86 milhões de execuções, 617 entradas no corpus;
  - `FuzzLerPublica`: 47,0 milhões de execuções, 130 entradas no corpus.

