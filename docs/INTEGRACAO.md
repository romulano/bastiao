# Integrar um serviço ao Bastião

Guia para ligar um serviço real (F5 do [PLANO.md](../PLANO.md)). Os nomes são genéricos:
**serviçoA** pede e **serviçoB** atende. Um mesmo serviço pode fazer os dois papéis. O exemplo
completo e testado está em `cmd/exemplo` e no `compose.teste.yaml` (`make e2e`).

O que cada um guarda:

| quem | guarda | nunca tem |
|---|---|---|
| serviço | a **própria** chave privada (arquivo 0600) e a **pública** do Bastião | chave de qualquer outro serviço |
| Bastião | a própria privada e as **públicas** dos serviços | conteúdo em disco |

## 1. Rede

O serviço entra na `bastiao_net` além das redes que já usa. O Bastião continua sem porta no host
e sem saída. Quem atende pedidos precisa ser alcançável pelo nome na `bastiao_net`.

```yaml
services:
  servico-b:
    # ...
    environment:
      BASTIAO_URL: http://bastiao:8080
      BASTIAO_CHAVE_PUBLICA: ${BASTIAO_CHAVE_PUBLICA}   # docker exec bastiao /bastiao chave publica
      BASTIAO_CHAVE_PRIVADA: /dados/bastiao/chave
    volumes:
      - servico_b_bastiao:/dados/bastiao               # só a privada deste serviço
    networks: [padrao, bastiao]

volumes:
  servico_b_bastiao:

networks:
  bastiao:
    external: true
    name: bastiao_net
```

## 2. Serviço em Go: SDK `pkg/cliente`

### 2.1 Dependência

O módulo se chama `bastiao` e ainda não tem repositório publicado (PLANO §14, Q1). Enquanto isso:

```
// go.mod do serviço
require bastiao v0.0.0
replace bastiao => ../Bastiao
```

Para o build em Docker, a pasta do Bastião precisa estar no contexto. Uma opção é usar
`additional_contexts: { bastiao: ../Bastiao }` no compose e `COPY --from=bastiao` no Dockerfile.
**Essa opção ainda não foi testada aqui.** Testado de verdade, até agora, só o build dentro deste
repositório.

### 2.2 Código

```go
c, err := cliente.Novo(cliente.Config{
    Nome:         "servico-a",                          // como cadastrado no Bastião
    URL:          os.Getenv("BASTIAO_URL"),
    ChavePrivada: os.Getenv("BASTIAO_CHAVE_PRIVADA"),
    ChaveBastiao: os.Getenv("BASTIAO_CHAVE_PUBLICA"),
    GerarChave:   true,                                 // cria a privada na primeira vez
})
log.Info("chave pública para cadastrar no Bastião", "publica", c.Publica().String())
```

**Quem pede** (serviçoA):

```go
resp, err := c.Pedir(ctx, "servico-b", "consultar", conteudo)
switch {
case errors.Is(err, cliente.ErrRecusado): // sem permissão, não cadastrado, revogado (motivo na auditoria)
case errors.Is(err, cliente.ErrLimite):   // limite de taxa: tentar de novo em instantes
case errors.As(err, new(*cliente.ErroRemoto)): // o serviçoB respondeu erro
}
```

**Quem atende** (serviçoB) monta a rota `/bastiao/v1/receber` na porta que escuta na `bastiao_net`:

```go
mux.Handle(cliente.RotaReceber, c.Atender(map[string]cliente.Operacao{
    "consultar": func(ctx context.Context, origem string, conteudo []byte) ([]byte, error) {
        // origem vem do Bastião, já conferida
        return resultado, nil
        // erro mostrado a quem pediu: &cliente.Erro{Mensagem: "..."}; qualquer outro vira "erro interno"
    },
}))
```

## 3. Cadastro (só pelo socket administrativo)

```bash
docker exec bastiao /bastiao chave publica                    # vai para BASTIAO_CHAVE_PUBLICA dos serviços
docker exec bastiao /bastiao servico cadastrar servico-a --chave bastiao1:... --endereco http://servico-a:8080
docker exec bastiao /bastiao servico cadastrar servico-b --chave bastiao1:... --endereco http://servico-b:8080
docker exec bastiao /bastiao operacao declarar servico-b consultar --janela 1m --limite 65536
docker exec bastiao /bastiao permissao conceder servico-a servico-b consultar
```

- Negação por padrão: sem `permissao conceder`, nada passa, nem no sentido inverso.
- `--janela` é o tempo máximo para o serviçoB responder (padrão 5 min). `--limite` é o tamanho
  máximo do conteúdo (padrão 1 MiB, teto 2 MiB).
- O endereço é informado pelo Bastião a quem pede. O serviçoA não precisa saber onde o serviçoB
  está.

## 4. Operação

**Trocar a chave de um serviço** sem parar (testado em `TestTrocaDeChaveDoServico`):

1. gerar a nova: `bastiao gerar-chave --saida nova.chave` (ou deixar o SDK gerar num caminho novo);
2. o serviço passa a carregar as duas, a antiga primeiro: `BASTIAO_CHAVE_PRIVADA=/dados/bastiao/chave,/dados/bastiao/nova.chave`;
3. `servico chave-adicionar servico-b <nova pública>`: o Bastião passa a selar para a nova;
4. o serviço passa a carregar só a nova;
5. `servico chave-revogar servico-b <antiga pública ou impressão>`.

**Trocar a chave do Bastião** (testado no `make e2e`):

1. `chave preparar` e anotar a `proxima`;
2. `BASTIAO_CHAVE_PUBLICA=<atual>,<proxima>` nos serviços;
3. `chave promover`;
4. `BASTIAO_CHAVE_PUBLICA=<nova>` nos serviços;
5. `chave descartar`.

**Cortar um serviço**: `servico revogar <nome>`. O corte vale no pedido seguinte e cancela os
pedidos pendentes dele.

## 5. Cuidados no serviço que atende

- **Uso único é por processo.** O serviçoB lembra em memória os `id`s dos pacotes que já executou.
  Se ele reiniciar, ou tiver várias réplicas, um pacote capturado na rede ainda pode ser executado
  mais uma vez dentro da validade (60 s). Por isso, operações que mudam estado devem ser
  idempotentes do lado do serviço. A solução central está no PLANO §13.
- Não registrar `conteudo` em log. O SDK não registra nada.
- Hoje, o handler do SDK prende a chamada HTTP enquanto a operação roda. Operações longas devem
  caber na `--janela` e no timeout do cliente HTTP de quem pede.

## 6. Serviço em outra linguagem

O SDK é só Go. Outra linguagem implementa o protocolo abaixo com **libsodium** (`crypto_box_easy`
e `crypto_box_open_easy`, compatíveis com o NaCl `box` do Go: X25519 + XSalsa20-Poly1305, nonce
de 24 bytes).

**Chaves.** A pública é `bastiao1:` seguido de base64url **sem** preenchimento dos 32 bytes. O
arquivo da privada é `bastiao1-privada:` seguido de base64url dos 32 bytes, com permissão 0600.

**Envelope** (todo POST ao Bastião e toda resposta dele):

```json
{"v":1,"de":"servico-a","para":"bastiao","nonce":"<base64>","cifra":"<base64>"}
```

- `nonce` e `cifra` vão em base64 **padrão**, com preenchimento.
- `cifra = crypto_box_easy(interno, nonce, pública_do_destino, minha_privada)`.
- O interno é:

  ```json
  {"de":"servico-a","para":"bastiao","id":"<32 hex aleatórios>","em":"2026-12-18T12:00:00Z","corpo":{...}}
  ```

- Quem abre confere quatro coisas: `de`/`para` iguais aos do cabeçalho, `em` dentro de ±30 s,
  `id` nunca visto e JSON sem campo desconhecido.

**Ida e volta:**

| passo | chamada | corpo dentro do envelope | o que volta |
|---|---|---|---|
| 1 | A → `POST http://bastiao:8080/v1/cifrar` | `{"para","operacao","conteudo"}` | envelope do Bastião com `{"pacote","id","endereco","expira"}` |
| 2 | A → `POST <endereco>/bastiao/v1/receber` | o corpo HTTP são os bytes de `pacote` | os bytes do pacote de resposta |
| 3 | B abre o pacote | `{"tipo":"pedido","origem","destino","operacao","id","emitido","expira","conteudo"}` | — |
| 4 | B → `POST http://bastiao:8080/v1/responder` | `{"ref":<id do pacote>,"status":"ok"\|"erro","conteudo"}` | envelope do Bastião com `{"pacote"}` |
| 5 | B devolve esse `pacote` como corpo da resposta HTTP do passo 2 | — | — |
| 6 | A abre o pacote de resposta | `{"tipo":"resposta","origem","destino","operacao","id","ref","emitido","expira","status","conteudo"}` | — |

`conteudo` vai sempre em base64 padrão. Um pacote é um envelope com `de = "bastiao"`. Quem o abre
confere seis coisas:
- `de` é o Bastião;
- `destino` = o próprio nome;
- o `tipo` esperado;
- `expira` no futuro;
- `id` nunca usado;
- na resposta, também `ref` = o `id` do passo 1 e `origem` = o destino pedido.

Erros HTTP do Bastião são genéricos: 403 `recusado`, 400 `pedido inválido`, 413 `grande demais`,
429 `devagar`, 503 `ocupado`. O motivo fica só na auditoria (`auditoria ultimas 50`).

## 7. Critério de pronto da F5

1. Um pedido real faz ida e volta pelo serviço integrado.
2. Repetir o mesmo pacote ao serviçoB é recusado (403).
3. `docker exec bastiao /bastiao auditoria verificar` mostra a cadeia íntegra.
4. Nenhum conteúdo aparece em `docker logs` do Bastião nem do serviço.
