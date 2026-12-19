# Segurança do Bastião: regra → onde → como foi conferido

Cada linha do [PLANO.md](../PLANO.md) §3.3 (conferências do fluxo) e §5 (modelo de ameaça) aponta
para o código que a cumpre e para o teste que prova. Tudo roda com:

| comando | o que roda |
|---|---|
| `make verificar` | gofmt, go vet, staticcheck, `go test -race` (unidade + integração), govulncheck, gosec |
| `make isolamento` | `scripts/provar-isolamento.sh` contra o Bastião de pé (27 conferências, com controles positivos) |
| `make e2e` | `scripts/teste-ponta-a-ponta.sh`: Bastião + servico-a + servico-b em Docker, com tcpdump na rede |
| `make fuzz` | fuzz do abridor de envelope e do leitor de chave pública |

Abreviações dos testes: **env** = `pkg/envelope`, **int** = `internal/integracao`, **e2e** =
`scripts/teste-ponta-a-ponta.sh`, **iso** = `scripts/provar-isolamento.sh`.

## 1. Conferências do fluxo (PLANO §3.3)

| conferência | onde | teste |
|---|---|---|
| `box` em todo trecho | `pkg/envelope/envelope.go` (`Fechar`, `Abrir`) | env `TestIdaEVolta`, `TestSoODestinatarioAbre`; e2e "nada em claro na rede" (tcpdump nos namespaces do Bastião e do servico-b, com controle positivo de texto claro) |
| autenticação do remetente | `box.Open` com a pública cadastrada do remetente (`Abridor.ChavesDe`) | env `TestRemetenteFalso`; int `TestChaveNaoCadastrada`, `TestBastiaoFalso` |
| `de`/`para` repetidos dentro do `box` | `Abridor.Abrir` compara cabeçalho e parte interna | env `TestCabecalhoTrocadoERecusado` |
| horário + `id` no envelope | `Abridor.Abrir` (tolerância ±30 s) + `pkg/envelope/vistos.go` | env `TestHorario`, `TestReenvioERecusado`, `TestVistosTeto`; int `TestReenvioAoBastiao` |
| `id` de uso único no pacote | `Abridor.AbrirPacote` + vistos do destinatário | env `TestPacoteUsoUnico`; int `TestReenvioDoPacoteAoDestino` |
| validade do pacote (60 s) | `conferirPacote` em `pkg/envelope/pacote.go` | env `TestPacoteVencido` |
| `destino` dentro do pacote | `AbrirPacote` confere `Destino == Eu` | env `TestPacoteParaOutroDestino`; int `TestPacoteEntregueAOutroServico` |
| Bastião confere `ref` → pedido de A para B | `internal/pendentes` (`Responder`: destino certo, uma vez, dentro da janela) | `internal/pendentes` `TestRespostaUnicaDoDestinoCerto`, `TestJanela`, `TestUmaRespostaSobConcorrencia` (1000 goroutines); int `TestRespostaForjada` |
| A confere `ref` = seu `id` | `pkg/cliente` (`Pedir`) | int `TestRespostaForjada`, `TestFluxoCompleto` |
| só o Bastião sela pacotes | `AbrirPacote` exige `de = bastiao` | env `TestPacoteNaoSeladoPeloBastiao`, `TestEnvelopeComumNaoEPacote` |
| um byte alterado em qualquer lugar | cifra autenticada do `box` | env `TestQualquerByteAlteradoERecusado` (altera, um por vez, cada byte da cifra e do nonce) |
| JSON estrito (campo desconhecido, lixo depois) | `DecodificarCorpo` (`DisallowUnknownFields` + bytes restantes) | env `TestFormatosRecusados`, `TestPacoteMalformado`, `TestPacoteJSONNaoTemCampoExtra`; `FuzzAbrir` |

## 2. Permissões (PLANO §4)

| regra | onde | teste |
|---|---|---|
| negação por padrão | `registro.Permitido`: sem linha, sem permissão | int `TestSemPermissao`; e2e "operação declarada mas não concedida", "sentido inverso" |
| só operação do catálogo pode ser concedida | chave estrangeira em `0001_inicial.sql` + `registro.Conceder` | `internal/store` `TestRegrasDoBanco`; `internal/registro` `TestPermissoes`, `TestRemoverOperacaoLevaPermissoes` |
| limite de tamanho por operação | `nucleo.cifrar` compara com `regra.Limite` | int `TestLimiteDaOperacao` |
| nome `bastiao` reservado | `CHECK (nome <> 'bastiao')` no banco + `registro.Cadastrar` | `internal/registro` `TestNomesEEnderecos` |

## 3. Modelo de ameaça (PLANO §5)

| ameaça | defesa | teste |
|---|---|---|
| acesso a partir do host ou da internet | sem `ports:`; rede `internal: true` + `gateway_mode_ipv4=isolated` | iso: "nenhuma porta publicada", "ponte sem IP no host", "host sem rota", "sem rota padrão", com controle positivo de internet numa rede comum |
| container intruso na rede | sem chave cadastrada, o envelope não abre; recusa genérica | e2e "intruso na rede mandando lixo ao servico-b/Bastião: 403"; `internal/api` `TestRecusaGenerica` |
| escuta do tráfego | todo conteúdo em `box` | e2e: a mensagem marcada não aparece (nem em maiúsculas) nas capturas; nem o nome da operação. A captura comprovadamente enxerga texto claro (controle) e viu as três chamadas |
| Bastião falso | serviços fixam a pública do Bastião (`ChaveBastiao`) | int `TestBastiaoFalso` |
| adulteração | cifra autenticada | env `TestQualquerByteAlteradoERecusado`; `FuzzAbrir` |
| serviço lendo mensagem de outro | cada pacote cifrado para um destinatário | env `TestSoODestinatarioAbre`; int `TestPacoteEntregueAOutroServico`; e2e "volume do servico-a só tem a própria chave" |
| vazamento do banco | banco só com chaves públicas e regras (BLOB de 32 bytes) | e2e "volume de dados (banco, WAL) sem conteúdo", com controle de que a busca acha o que está lá |
| vazamento por log | log e auditoria só com quem, para quem, operação, id e resultado | e2e "auditoria não guarda conteúdo", "log do Bastião sem conteúdo" |
| Bastião comprometido por RCE | `scratch` sem shell, uid 65532, raiz só leitura, `cap_drop: ALL`, `no-new-privileges`, limites de pids/memória, sem socket do Docker, sem internet | iso: "uid 65532", "raiz só leitura", "cap_drop ALL", "nenhuma capability adicionada", "no-new-privileges", "não privilegiado", "limite de processos", "limite de memória", "sem socket do Docker" |
| inundação de pedidos | limite por IP antes de autenticar (200/s, rajada 400); por serviço depois (50/s, rajada 100) em `/v1/cifrar`; em `/v1/responder` só a resposta **recusada** gasta ficha (a certa já corresponde a um pedido limitado) | `internal/api` `TestLimitePorIP`; int `TestLimiteDeTaxaDoServico` (rajada estourada vira `ErrLimite`, um serviço não gasta o limite do outro, o destino continua respondendo, resposta inválida repetida vira 429); `internal/limite` `TestRajadaEReposicao`, `TestTetoDeChaves`, `TestTemNaoGasta` |
| conexão lenta presa | timeouts de cabeçalho, leitura, escrita e ociosidade; cabeçalho até 64 KiB | `internal/api` `TestServidorComTravas` |
| corpo gigante | `MaxBytesReader` de 4 MiB; conteúdo até o limite da operação | `internal/api` `TestCorpoGrande`; int `TestLimiteDaOperacao` |
| auditoria adulterada | cadeia SHA-256 linha a linha | `internal/auditoria` `TestCadeia` (alteração e remoção detectadas); e2e "cadeia de hash íntegra" |
| administração pela rede | socket unix 0600 em tmpfs 0700; uid conferido por `SO_PEERCRED`; só `docker exec` | `internal/admin` `TestPermissaoDoSocket`, `TestPastaAbertaRecusada`, `TestArquivoNoLugarDoSocketRecusado`; iso "socket 0600" |
| chave privada exposta no disco | arquivo 0600 criado com `O_EXCL`; pasta 0700 do próprio uid | `pkg/identidade` `TestArquivoDaPrivada`; `internal/chaves` `TestPastaAbertaRecusada` |
| chave do Bastião vazada ou perdida | troca com sobreposição (preparar → promover → descartar); backup cifrado (scrypt + secretbox) | int `TestTrocaDeChaveDoBastiao`; `internal/chaves` `TestTroca`; `internal/backup` `TestIdaEVolta`, `TestSenhaCurtaERecusada`, `TestNaoEBackup`; e2e "troca da chave do Bastião sem parar" e "backup cifrado e restauração num Bastião novo" (com senha errada recusada) |
| serviço comprometido | revogação na hora, que cancela os pedidos pendentes dele | int `TestRevogacaoNaHora`; e2e "servico-a recusado logo em seguida" (~150 ms medidos, já incluindo o `docker exec`) |
| **limite aceito**: o Bastião vê o conteúdo | só em memória; `clear` dos buffers depois do uso; nunca em log, auditoria ou banco | os três testes de vazamento acima |
| **limite aceito**: pacote capturado entregue antes | uso único no destinatário; a resposta sai cifrada para o dono real | env `TestPacoteUsoUnico`; int `TestReenvioDoPacoteAoDestino` |
| **fora do modelo**: root no host Docker | o host é a fronteira de confiança | — |

## 4. Análise estática

- **gosec v2.30.0**: limpo. Os apontamentos foram tratados assim:
  - erros ignorados de verdade: corrigidos (`estado` agora devolve erro se a contagem falhar);
  - `linhas.Err()` passou a ser conferido em `RevogarChave` e `Listar`. Antes, um erro no meio da
    leitura poderia contar errado as chaves ativas;
  - achado ao escrever o teste do limite (fora do gosec): a resposta do destino gastava o mesmo
    limite que os pedidos dele, então um serviço muito chamado estourava o próprio limite só
    respondendo. Corrigido como descrito na linha "inundação de pedidos";
  - `Close`/`Remove` em caminho de erro: viraram `_ =` explícitos;
  - G115 (uid `int` → `uint32`, `seq` e `len` → `uint64`) e G304 (caminho vindo da configuração
    local ou do operador, nunca da rede): anotados com `#nosec` e o motivo na mesma linha.
- **govulncheck v1.11.0**: nenhuma vulnerabilidade.
- **staticcheck v0.8.2**: limpo.

## 5. Fuzz

`FuzzAbrir` (abridor de envelope e de pacote) e `FuzzLerPublica` (leitor da chave pública), com
`make fuzz FUZZTIME=5m`. O resultado da última rodada fica registrado no PLANO.md §15.
