<p align="center"><img src="img/logo.svg" alt="Bastião" width="420"></p>

# Bastião

Cofre de cifra entre serviços. Um serviço entrega a mensagem ao Bastião, cifrada para ele. O
Bastião confere a permissão, cifra a mensagem para o destinatário e devolve. O próprio serviço
leva o pacote até o destinatário. Nenhum serviço tem a chave de outro serviço, e nada trafega em
texto puro. Plano completo: [PLANO.md](PLANO.md).

**Estado: pronto e funcional.** F0–F4 e F6 concluídas. A F5 (primeiro serviço real) aguarda a
escolha do serviço: o guia está em [docs/INTEGRACAO.md](docs/INTEGRACAO.md).

## Subir

Só precisa de Docker e `make` no host.

```bash
make verificar     # gofmt + vet + staticcheck + testes (-race) + govulncheck + gosec, tudo em container
make subir         # constrói a imagem e sobe o Bastião
make isolamento    # prova o isolamento; deve terminar em "isolamento: tudo passou"
make e2e           # ponta a ponta: Bastião + 2 serviços de exemplo, tcpdump, troca de chave, backup
make fuzz          # fuzz do envelope e da chave pública (FUZZTIME=30s por alvo)
make estado        # estado pelo socket administrativo
make backup        # backup cifrado com senha
```

## Usar

```bash
docker exec bastiao /bastiao chave publica                       # pública do Bastião, para os serviços
docker exec bastiao /bastiao servico cadastrar servico-a --chave bastiao1:... --endereco http://servico-a:8080
docker exec bastiao /bastiao operacao declarar servico-b consultar --janela 1m
docker exec bastiao /bastiao permissao conceder servico-a servico-b consultar
docker exec bastiao /bastiao auditoria verificar
docker exec bastiao /bastiao ajuda                               # todos os comandos
```

No serviço, em Go:

```go
resp, err := c.Pedir(ctx, "servico-b", "consultar", conteudo)            // quem pede
mux.Handle(cliente.RotaReceber, c.Atender(map[string]cliente.Operacao{  // quem atende
    "consultar": func(ctx context.Context, origem string, conteudo []byte) ([]byte, error) { ... },
}))
```

Restaurar um backup num Bastião novo (volumes vazios):

```bash
docker compose run --rm -T --no-deps -v $PWD/bastiao.backup:/restauro/backup:ro bastiao \
  restaurar /restauro/backup < arquivo-com-a-senha
```

## Isolamento

| o quê | como |
|---|---|
| Nenhuma porta no host | o `compose.yaml` não tem `ports:` |
| Nem o host alcança | rede `bastiao_net` com `gateway_mode_ipv4=isolated`: a ponte não tem IP no host |
| Sem internet | rede `internal: true`; o namespace do Bastião não tem rota padrão |
| Container mínimo | imagem `scratch` (~16 MB, sem shell), uid 65532, raiz só leitura, `cap_drop: ALL`, `no-new-privileges`, limites de memória e processos |
| Administração sem rede | socket unix 0600 num tmpfs 0700, só por `docker exec bastiao /bastiao ...`; confere o uid de quem conecta |

Um serviço entra na rede declarando-a como externa:

```yaml
networks:
  bastiao:
    external: true
    name: bastiao_net
```

## Organização

| pasta | conteúdo |
|---|---|
| `cmd/bastiao` | binário único: `servir`, administração, `gerar-chave`, `backup`, `restaurar` |
| `cmd/exemplo` | serviço de demonstração (usado como servico-a e servico-b no `make e2e`) |
| `pkg/identidade` | par de chaves X25519, formato `bastiao1:`, arquivo 0600 |
| `pkg/envelope` | envelope e pacote (NaCl box), uso único, validade |
| `pkg/cliente` | SDK Go: `Pedir`, `Atender` |
| `internal/nucleo` | `/v1/cifrar` e `/v1/responder`: permissões, limites, auditoria |
| `internal/api` | servidor HTTP na `bastiao_net`, limite por IP, recusas genéricas |
| `internal/registro` | serviços, chaves, operações, permissões |
| `internal/pendentes` | pedidos em memória, resposta única, janela |
| `internal/chaves` | chave do Bastião: preparar → promover → descartar |
| `internal/auditoria` | registro encadeado por SHA-256 |
| `internal/limite` | limite de taxa (balde de fichas) |
| `internal/backup` | backup cifrado com senha (scrypt + secretbox) |
| `internal/config`, `store`, `admin` | configuração por ambiente, SQLite + migrações, socket administrativo |
| `internal/integracao` | testes de integração do fluxo inteiro |
| `scripts/` | `provar-isolamento.sh`, `teste-ponta-a-ponta.sh` |
| `docs/SEGURANCA.md` | cada regra → onde está → qual teste prova |
| `docs/INTEGRACAO.md` | como ligar um serviço (Go ou outra linguagem) |
| `img/` | logo: `logo.svg` (vetorial), `logo.png` (fundo transparente), `favicon.png` (64×64); `logo.webp` é o original |
