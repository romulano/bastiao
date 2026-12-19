#!/usr/bin/env bash
# Teste de ponta a ponta em Docker (F3 + F6 do PLANO.md): Bastião + servico-a + servico-b na rede
# interna bastiao_teste_net. Prova:
#   - ida e volta funcionando; recusas (sem permissão, operação não liberada);
#   - nada em claro na rede (tcpdump nos namespaces do Bastião e do servico-b, com controle positivo);
#   - servico-a não tem chave nenhuma do servico-b;
#   - troca da chave do Bastião sem parar; backup cifrado e restauração num Bastião novo;
#   - revogação imediata; auditoria íntegra.
# MANTER=1 deixa o ambiente de pé no fim.
set -uo pipefail
cd "$(dirname "$0")/.."

P="docker compose -f compose.teste.yaml"
B=bastiao-teste
A=bastiao-teste-a
SB=bastiao-teste-b
REDE=bastiao_teste_net
TMP=$(mktemp -d)
SENHA="senha-de-teste-$(date +%s)-longa"
MARCA="segredo-$RANDOM$RANDOM"

passou=0
falhou=0
ok()    { echo "  ok    $1"; passou=$((passou + 1)); }
falha() { echo "  FALHA $1"; falhou=$((falhou + 1)); }
etapa() { echo; echo "== $1"; }

limpar() {
	docker rm -f "$B-escuta-bastiao" "$B-escuta-b" >/dev/null 2>&1 || true
	if [ "${MANTER:-0}" != "1" ]; then $P down -v --remove-orphans >/dev/null 2>&1 || true; fi
	rm -rf "$TMP"
}
trap limpar EXIT

publica_do_bastiao() { docker exec "$B" /bastiao chave publica | grep -o '"atual": *"bastiao1:[A-Za-z0-9_-]*"' | grep -o 'bastiao1:[A-Za-z0-9_-]*'; }
pedir() { docker exec "$A" /exemplo pedir "$@" 2>&1; }
adm() { docker exec "$B" /bastiao "$@"; }
esperar_servicos() {
	for _ in $(seq 1 50); do
		if docker exec "$A" /exemplo chave-publica >/dev/null 2>&1 && docker exec "$SB" /exemplo chave-publica >/dev/null 2>&1 &&
			[ "$(docker inspect -f '{{.State.Running}}' "$A" "$SB" | sort -u)" = "true" ]; then
			sleep 0.5
			return 0
		fi
		sleep 0.2
	done
	return 1
}
subir_servicos() { # subir_servicos <chaves públicas do Bastião>
	BASTIAO_CHAVE_PUBLICA="$1" $P up -d --no-deps --force-recreate servico-a servico-b >/dev/null 2>&1 && esperar_servicos
}

etapa "preparar"
$P down -v --remove-orphans >/dev/null 2>&1
BASTIAO_CHAVE_PUBLICA= $P build >/dev/null 2>&1 && ok "imagens construídas" || { falha "build"; exit 1; }
docker build -q -t bastiao-escuta:teste -f scripts/escuta.Dockerfile scripts >/dev/null && ok "imagem de escuta (tcpdump)" || falha "imagem de escuta"
BASTIAO_CHAVE_PUBLICA= $P up -d --wait bastiao >/dev/null 2>&1 && ok "Bastião de pé" || { falha "Bastião não subiu"; exit 1; }
PUB=$(publica_do_bastiao)
[ -n "$PUB" ] && ok "pública do Bastião: ${PUB:0:20}..." || { falha "pública do Bastião"; exit 1; }
subir_servicos "$PUB" && ok "servico-a e servico-b de pé" || { falha "serviços não subiram"; $P logs; exit 1; }
PA=$(docker exec "$A" /exemplo chave-publica)
PB=$(docker exec "$SB" /exemplo chave-publica)

etapa "cadastro (só pelo socket administrativo)"
adm servico cadastrar servico-a --chave "$PA" --endereco http://servico-a:8080 >/dev/null && ok "servico-a cadastrado" || falha "cadastrar servico-a"
adm servico cadastrar servico-b --chave "$PB" --endereco http://servico-b:8080 >/dev/null && ok "servico-b cadastrado" || falha "cadastrar servico-b"
for op in maiusculas quem falhar eco; do adm operacao declarar servico-b "$op" --janela 1m --limite 4096 >/dev/null || falha "declarar $op"; done
for op in maiusculas quem falhar; do adm permissao conceder servico-a servico-b "$op" >/dev/null || falha "conceder $op"; done
ok "operações declaradas; eco declarada mas NÃO concedida"

etapa "escuta da rede (tcpdump nos namespaces do Bastião e do servico-b)"
docker run -d --name "$B-escuta-bastiao" --network "container:$B" --cap-add NET_RAW --cap-add NET_ADMIN bastiao-escuta:teste -i any -A -s 0 -l tcp >/dev/null
docker run -d --name "$B-escuta-b" --network "container:$SB" --cap-add NET_RAW --cap-add NET_ADMIN bastiao-escuta:teste -i any -A -s 0 -l tcp >/dev/null
sleep 2
ok "escutas ligadas"

etapa "ida e volta"
r=$(pedir servico-b maiusculas "$MARCA")
[ "$r" = "${MARCA^^}" ] && ok "servico-a → servico-b maiusculas: $r" || falha "maiusculas (veio: $r)"
r=$(pedir servico-b quem x)
[ "$r" = "servico-a" ] && ok "servico-b sabe quem pediu (pelo Bastião): $r" || falha "quem (veio: $r)"
r=$(pedir servico-b falhar x)
echo "$r" | grep -q "falha pedida pelo exemplo" && ok "erro da operação chega a quem pediu" || falha "falhar (veio: $r)"

etapa "recusas"
r=$(pedir servico-b eco "$MARCA")
echo "$r" | grep -q recusado && ok "operação declarada mas não concedida: recusado" || falha "eco sem permissão (veio: $r)"
r=$(docker exec "$SB" /exemplo pedir servico-a maiusculas x 2>&1)
echo "$r" | grep -q recusado && ok "sentido inverso sem permissão: recusado" || falha "inverso (veio: $r)"
r=$(pedir servico-z maiusculas x)
echo "$r" | grep -q recusado && ok "destino inexistente: recusado" || falha "destino inexistente (veio: $r)"
st=$(docker run --rm --network "$REDE" busybox:latest wget -q -S -O /dev/null --post-data '{"v":1}' http://servico-b:8080/bastiao/v1/receber 2>&1 | grep -o 'HTTP/1.1 [0-9]*' | head -1)
[ "$st" = "HTTP/1.1 403" ] && ok "intruso na rede mandando lixo ao servico-b: 403" || falha "intruso no servico-b ($st)"
st=$(docker run --rm --network "$REDE" busybox:latest wget -q -S -O /dev/null --post-data '{"v":1}' http://bastiao:8080/v1/cifrar 2>&1 | grep -o 'HTTP/1.1 [0-9]*' | head -1)
[ "$st" = "HTTP/1.1 403" ] && ok "intruso na rede mandando lixo ao Bastião: 403" || falha "intruso no Bastião ($st)"

etapa "controle positivo da escuta (texto claro de propósito)"
CONTROLE="controle-$RANDOM$RANDOM"
docker run --rm --network "$REDE" busybox:latest wget -q -O /dev/null --post-data "$CONTROLE" http://servico-b:8080/bastiao/v1/receber >/dev/null 2>&1
sleep 2
docker logs "$B-escuta-b" 2>/dev/null | grep -q "$CONTROLE" && ok "a escuta enxerga texto claro quando ele existe" || falha "controle: a escuta não viu o texto claro (a prova abaixo não vale)"

etapa "nada em claro na rede"
cap_b=$TMP/escuta-b.txt
cap_bastiao=$TMP/escuta-bastiao.txt
docker logs "$B-escuta-b" >"$cap_b" 2>/dev/null
docker logs "$B-escuta-bastiao" >"$cap_bastiao" 2>/dev/null
docker rm -f "$B-escuta-bastiao" "$B-escuta-b" >/dev/null 2>&1 || true
grep -q "POST /v1/cifrar" "$cap_bastiao" && ok "escuta do Bastião viu os pedidos (POST /v1/cifrar)" || falha "escuta do Bastião vazia"
grep -q "POST /bastiao/v1/receber" "$cap_b" && ok "escuta do servico-b viu a entrega do pacote" || falha "escuta do servico-b vazia"
grep -q "POST /v1/responder" "$cap_b" && ok "escuta do servico-b viu a resposta indo ao Bastião" || falha "escuta do servico-b sem /v1/responder"
if grep -qi "$MARCA" "$cap_b" "$cap_bastiao"; then falha "a mensagem ($MARCA) apareceu em claro na rede"; else ok "a mensagem não aparece em claro em nenhum trecho (nem em maiúsculas)"; fi
if grep -q '"maiusculas"\|"operacao"' "$cap_b" "$cap_bastiao"; then falha "nome da operação em claro na rede"; else ok "nem a operação aparece em claro"; fi

etapa "servico-a não tem chave do servico-b"
CHAVES_A=$(docker run --rm -v bastiao_teste_dados_a:/d:ro busybox:latest sh -c 'ls /d; cat /d/*' 2>/dev/null)
echo "$CHAVES_A" | grep -q "${PB#bastiao1:}" && falha "a pública do servico-b está no volume do servico-a" || ok "volume do servico-a só tem a própria chave"
docker exec "$A" /exemplo chave-publica | grep -q "^$PA$" && ok "a chave do servico-a é a dele" || falha "chave do servico-a"

etapa "troca da chave do Bastião sem parar"
NOVA=$(adm chave preparar | grep -o '"proxima": *"bastiao1:[A-Za-z0-9_-]*"' | grep -o 'bastiao1:[A-Za-z0-9_-]*')
[ -n "$NOVA" ] && ok "próxima chave preparada" || falha "chave preparar"
subir_servicos "$PUB,$NOVA" && ok "serviços aceitam as duas" || falha "serviços com as duas chaves"
[ "$(pedir servico-b maiusculas troca1)" = "TROCA1" ] && ok "funciona depois de preparar" || falha "depois de preparar"
adm chave promover >/dev/null && ok "chave promovida" || falha "chave promover"
[ "$(pedir servico-b maiusculas troca2)" = "TROCA2" ] && ok "funciona depois de promover" || falha "depois de promover"
subir_servicos "$NOVA" && adm chave descartar >/dev/null && ok "serviços só com a nova; anterior descartada" || falha "descartar"
[ "$(pedir servico-b maiusculas troca3)" = "TROCA3" ] && ok "funciona só com a nova" || falha "só com a nova"

etapa "backup cifrado e restauração num Bastião novo"
echo "$SENHA" | docker exec -i "$B" /bastiao backup >"$TMP/bastiao.backup" 2>"$TMP/backup.err"
[ -s "$TMP/bastiao.backup" ] && head -c 17 "$TMP/bastiao.backup" | grep -q "BASTIAO-BACKUP-1" && ok "backup gerado ($(stat -c %s "$TMP/bastiao.backup") bytes)" || falha "backup ($(cat "$TMP/backup.err"))"
grep -q "servico-a" "$TMP/bastiao.backup" && falha "backup tem texto claro" || ok "backup não revela nada sem a senha"
echo "curta" | docker exec -i "$B" /bastiao backup >/dev/null 2>&1 && falha "aceitou senha curta" || ok "senha curta recusada"
$P rm -sf bastiao >/dev/null 2>&1
docker volume rm bastiao_teste_dados bastiao_teste_chaves >/dev/null 2>&1 && ok "Bastião e volumes apagados (perda total simulada)" || falha "apagar volumes"
chmod 0644 "$TMP/bastiao.backup"
echo "senha-errada-mas-longa" | BASTIAO_CHAVE_PUBLICA= $P run --rm -T --no-deps -v "$TMP/bastiao.backup:/restauro/backup:ro" bastiao restaurar /restauro/backup >/dev/null 2>&1 &&
	falha "restaurou com senha errada" || ok "senha errada recusada na restauração"
echo "$SENHA" | BASTIAO_CHAVE_PUBLICA= $P run --rm -T --no-deps -v "$TMP/bastiao.backup:/restauro/backup:ro" bastiao restaurar /restauro/backup >"$TMP/rest.out" 2>&1 &&
	ok "backup restaurado em volumes novos" || falha "restaurar ($(cat "$TMP/rest.out"))"
BASTIAO_CHAVE_PUBLICA= $P up -d --wait --no-deps bastiao >/dev/null 2>&1 && ok "Bastião restaurado de pé" || falha "subir restaurado"
[ "$(publica_do_bastiao)" = "$NOVA" ] && ok "mesma chave do Bastião depois de restaurar" || falha "chave depois de restaurar"
[ "$(pedir servico-b maiusculas restaurado)" = "RESTAURADO" ] && ok "serviços funcionam sem mudar nada" || falha "depois de restaurar"

etapa "revogação imediata"
inicio=$(date +%s%N)
adm servico revogar servico-a >/dev/null && ok "servico-a revogado" || falha "revogar"
r=$(pedir servico-b maiusculas depois)
fim=$(date +%s%N)
echo "$r" | grep -q recusado && ok "servico-a recusado logo em seguida ($(( (fim - inicio) / 1000000 )) ms incluindo o docker exec)" || falha "revogado ainda pede (veio: $r)"

etapa "auditoria"
adm auditoria verificar | grep -q "auditoria íntegra" && ok "cadeia de hash íntegra" || falha "auditoria verificar"
if adm auditoria ultimas 500 | grep -qi "$MARCA"; then falha "conteúdo na auditoria"; else ok "auditoria não guarda conteúdo"; fi
adm auditoria ultimas 500 | grep -q '"resultado": "recusado: sem permissão servico-a → servico-b → eco"' && ok "recusa registrada com o motivo" || falha "motivo da recusa na auditoria"

etapa "logs sem conteúdo"
if docker logs "$B" 2>&1 | grep -qi "$MARCA"; then falha "conteúdo no log do Bastião"; else ok "log do Bastião sem conteúdo"; fi
docker run --rm -v bastiao_teste_dados:/d:ro busybox:latest grep -rqi "$MARCA" /d 2>/dev/null &&
	falha "conteúdo gravado no volume de dados do Bastião" || ok "volume de dados (banco, WAL) sem conteúdo"
docker run --rm -v bastiao_teste_dados:/d:ro busybox:latest grep -rq "servico-a" /d 2>/dev/null &&
	ok "controle: a busca no volume acha o que está lá (nome do serviço)" || falha "controle: busca no volume não achou nem o nome do serviço"

echo
echo "passou: $passou  falhou: $falhou"
if [ "$falhou" -eq 0 ]; then echo "ponta a ponta: tudo passou"; else exit 1; fi
