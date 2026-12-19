<p align="center"><img src="img/logo.svg" alt="Bastião" width="380"></p>

<h1 align="center">Bastião</h1>

<p align="center">
  Cofre de cifra entre serviços: nenhum serviço tem a chave de outro e nada trafega em texto puro.
</p>

<p align="center">
  <img alt="Go 1.27" src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white">
  <img alt="Docker" src="https://img.shields.io/badge/roda%20s%C3%B3%20em-Docker-2496ED?logo=docker&logoColor=white">
  <img alt="Nenhuma porta no host" src="https://img.shields.io/badge/portas%20no%20host-nenhuma-success">
  <img alt="Estado" src="https://img.shields.io/badge/estado-pronto%20e%20funcional-success">
</p>

---

## O que é

Quando o **serviçoA** precisa pedir algo ao **serviçoB**, os dois passam pelo Bastião:

1. o serviçoA entrega a mensagem ao Bastião, cifrada para ele;
2. o Bastião confere se A pode pedir **aquela operação** a B e devolve a mensagem selada **só para B**;
3. o próprio serviçoA leva esse pacote até o serviçoB, sem conseguir abri-lo;
4. a resposta faz o mesmo caminho na volta.

O Bastião só cifra, decifra e confere permissões. Ele **nunca abre conexão com ninguém**, não fica
exposto no host e não tem saída para a internet.

```mermaid
sequenceDiagram
    participant A as serviçoA
    participant BA as Bastião
    participant B as serviçoB

    A->>BA: 1. pedido cifrado para o Bastião
    BA->>BA: confere a permissão A → B → operação
    BA-->>A: pacote selado só para B
    A->>B: 2. entrega o pacote (A não consegue abrir)
    B->>BA: 3. resposta cifrada para o Bastião
    BA-->>B: pacote selado só para A
    B-->>A: 4. devolve o pacote (B não consegue abrir)
```

### Quem guarda o quê

| quem | guarda | nunca tem |
|---|---|---|
| cada serviço | a **própria** chave privada e a **pública** do Bastião | chave de outro serviço, nem a pública |
| Bastião | a própria privada e as **públicas** dos serviços | conteúdo em disco ou em log |

### O que cada pacote garante

- **Sigilo e autoria:** NaCl `box` (X25519 + XSalsa20-Poly1305). Só o destinatário abre, e um byte
  alterado faz a abertura falhar.
- **Validade:** o pacote vale 60 segundos.
- **Uso único:** um `id` que já foi usado é recusado.
- **Destino certo:** pacote entregue a outro serviço é recusado.
- **Resposta legítima:** o Bastião só aceita uma resposta por pedido, vinda do serviço que foi
  chamado.

## Começar

Precisa só de **Docker** e **make**: build, testes e execução rodam em container.

```bash
git clone https://github.com/romulano/bastiao.git
cd bastiao
make subir        # constrói a imagem e sobe o Bastião na rede bastiao_net
make isolamento   # prova o isolamento; termina em "isolamento: tudo passou"
make estado       # estado pelo socket administrativo
```

Para ver o fluxo inteiro funcionando com dois serviços de exemplo, rode `make e2e`.

## Usar

### 1. Cadastrar os serviços e liberar as operações

A administração não passa pela rede: é só por `docker exec`, num socket unix dentro do container.

```bash
docker exec bastiao /bastiao chave publica        # pública do Bastião, para configurar nos serviços

docker exec bastiao /bastiao servico cadastrar servico-a --chave bastiao1:... --endereco http://servico-a:8080
docker exec bastiao /bastiao servico cadastrar servico-b --chave bastiao1:... --endereco http://servico-b:8080

docker exec bastiao /bastiao operacao declarar servico-b consultar --janela 1m --limite 65536
docker exec bastiao /bastiao permissao conceder servico-a servico-b consultar

docker exec bastiao /bastiao ajuda                # todos os comandos
```

Vale a **negação por padrão**: sem `permissao conceder`, nada passa, nem no sentido inverso.

### 2. Colocar o serviço na rede

```yaml
services:
  servico-a:
    environment:
      BASTIAO_URL: http://bastiao:8080
      BASTIAO_CHAVE_PUBLICA: bastiao1:...     # saída de "chave publica"
      BASTIAO_CHAVE_PRIVADA: /dados/bastiao/chave
    volumes:
      - servico_a_bastiao:/dados/bastiao
    networks: [padrao, bastiao]

networks:
  bastiao:
    external: true
    name: bastiao_net
```

### 3. Pedir e atender pelo SDK Go

```go
c, err := cliente.Novo(cliente.Config{
    Nome:         "servico-a",
    URL:          os.Getenv("BASTIAO_URL"),
    ChavePrivada: os.Getenv("BASTIAO_CHAVE_PRIVADA"),
    ChaveBastiao: os.Getenv("BASTIAO_CHAVE_PUBLICA"),
    GerarChave:   true, // cria a privada na primeira vez; c.Publica() é o que se cadastra
})

// quem pede
resp, err := c.Pedir(ctx, "servico-b", "consultar", conteudo)

// quem atende
mux.Handle(cliente.RotaReceber, c.Atender(map[string]cliente.Operacao{
    "consultar": func(ctx context.Context, origem string, conteudo []byte) ([]byte, error) {
        return resultado, nil // origem já vem conferida pelo Bastião
    },
}))
```

O guia completo está em [docs/INTEGRACAO.md](docs/INTEGRACAO.md). Ele inclui troca de chaves,
cuidados no serviço que atende e o **protocolo para serviços em outras linguagens**, compatível
com libsodium.

## Isolamento

| o quê | como |
|---|---|
| Nenhuma porta no host | o `compose.yaml` não tem `ports:` |
| Nem o host alcança | rede `bastiao_net` com `gateway_mode_ipv4=isolated`: a ponte não tem IP no host |
| Sem internet | rede `internal: true`; o container não tem rota padrão |
| Container mínimo | imagem `scratch` sem shell, uid 65532, raiz só leitura, `cap_drop: ALL`, `no-new-privileges`, limites de memória e processos |
| Administração sem rede | socket unix 0600 num tmpfs 0700; o uid de quem conecta é conferido por `SO_PEERCRED` |

Tudo isso é conferido por `make isolamento`. Cada recusa de rede tem um controle positivo, para o
teste não passar sem provar nada.

## Operação

```bash
make backup                                            # backup cifrado com senha (scrypt + secretbox)

docker exec bastiao /bastiao chave preparar            # troca da chave do Bastião sem parar nada:
docker exec bastiao /bastiao chave promover            #   preparar → serviços aceitam as duas → promover
docker exec bastiao /bastiao chave descartar           #   → serviços só com a nova → descartar

docker exec bastiao /bastiao servico revogar servico-a # corta na hora e cancela os pedidos pendentes
docker exec bastiao /bastiao auditoria verificar       # confere a cadeia de hash da auditoria
```

Para restaurar um backup num Bastião novo, com volumes vazios:

```bash
docker compose run --rm -T --no-deps -v $PWD/bastiao.backup:/restauro/backup:ro bastiao \
  restaurar /restauro/backup < arquivo-com-a-senha
```

## Verificação

| comando | o que faz |
|---|---|
| `make verificar` | gofmt, go vet, staticcheck, testes com `-race`, govulncheck e gosec |
| `make isolamento` | 27 conferências de isolamento contra o Bastião de pé |
| `make e2e` | Bastião e dois serviços em Docker. Confere, ponta a ponta: tcpdump sem texto claro na rede, troca de chave, backup e restauração, revogação, auditoria e logs sem conteúdo |
| `make fuzz` | fuzz do abridor de envelope e do leitor de chave pública (`FUZZTIME=30s` por alvo) |

Cada regra de segurança, onde ela está no código e qual teste a prova estão em
[docs/SEGURANCA.md](docs/SEGURANCA.md).

## Limites conhecidos

- **O Bastião vê o conteúdo**, porque decifra para cifrar de novo. O conteúdo fica só em memória
  e é apagado depois do uso.
- **Uso único por processo no serviço que atende.** Se o serviço reiniciar ou tiver réplicas, um
  pacote capturado pode ser executado mais uma vez dentro dos 60 s. Por isso, operações que mudam
  estado devem tolerar repetição.
- **Quem é root no host Docker controla tudo.** O host é a fronteira de confiança.

## Organização

| pasta | conteúdo |
|---|---|
| `cmd/bastiao` | binário único: servidor, administração, `gerar-chave`, `backup`, `restaurar` |
| `cmd/exemplo` | serviço de demonstração, usado como servico-a e servico-b no `make e2e` |
| `pkg/identidade` | par de chaves X25519, formato `bastiao1:`, arquivo 0600 |
| `pkg/envelope` | envelope e pacote (NaCl box), uso único, validade |
| `pkg/cliente` | SDK Go: `Pedir`, `Atender` |
| `internal/` | núcleo, API, registro, pendentes, chaves, auditoria, limites, backup, config, banco, socket administrativo e testes de integração |
| `scripts/` | prova de isolamento e teste de ponta a ponta |
| `docs/` | [SEGURANCA.md](docs/SEGURANCA.md) e [INTEGRACAO.md](docs/INTEGRACAO.md) |

O desenho completo, as decisões, o modelo de ameaça e o andamento das fases estão em
[PLANO.md](PLANO.md).
