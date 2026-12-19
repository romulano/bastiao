#!/usr/bin/env bash
# Prova, com o Bastião de pé, que ele está isolado (critério de saída da F0 no PLANO.md).
# Usa um container busybox descartável para testar a rede por dentro.
set -uo pipefail

CONTAINER=${CONTAINER:-bastiao}
REDE=${REDE:-bastiao_net}
PORTA=${PORTA:-8080}
TESTE_IMAGEM=${TESTE_IMAGEM:-busybox:latest}

passou=0
falhou=0
ok()    { echo "  ok    $1"; passou=$((passou + 1)); }
falha() { echo "  FALHA $1"; falhou=$((falhou + 1)); }
confere() { # confere <descrição> <comando...>: passa se o comando sair com 0
	local desc=$1; shift
	if "$@" >/dev/null 2>&1; then ok "$desc"; else falha "$desc"; fi
}
recusa() { # recusa <descrição> <comando...>: passa se o comando FALHAR
	local desc=$1; shift
	if "$@" >/dev/null 2>&1; then falha "$desc"; else ok "$desc"; fi
}
inspecionar() { docker inspect -f "$1" "$CONTAINER" 2>/dev/null; }

echo "== container"
estado=$(inspecionar '{{.State.Status}}/{{if .State.Health}}{{.State.Health.Status}}{{end}}')
[ "$estado" = "running/healthy" ] && ok "rodando e saudável" || falha "rodando e saudável (está: $estado)"

echo "== sem exposição no host"
portas=$(inspecionar '{{json .HostConfig.PortBindings}}')
[ "$portas" = "{}" ] || [ "$portas" = "null" ] && ok "nenhuma porta publicada" || falha "nenhuma porta publicada (tem: $portas)"
[ -z "$(docker port "$CONTAINER" 2>/dev/null)" ] && ok "docker port vazio" || falha "docker port vazio"
redes=$(inspecionar '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' | xargs)
[ "$redes" = "$REDE" ] && ok "só na rede $REDE" || falha "só na rede $REDE (está em: $redes)"
[ "$(docker network inspect -f '{{.Internal}}' "$REDE")" = "true" ] && ok "$REDE é internal" || falha "$REDE é internal"
modo=$(docker network inspect -f '{{index .Options "com.docker.network.bridge.gateway_mode_ipv4"}}' "$REDE")
[ "$modo" = "isolated" ] && ok "ponte sem IP no host (gateway_mode_ipv4=isolated)" || falha "ponte isolada (modo: $modo)"
ip=$(inspecionar "{{(index .NetworkSettings.Networks \"$REDE\").IPAddress}}")
recusa "host não alcança $ip:$PORTA" curl -s -m 3 "http://$ip:$PORTA/"
ip route get "$ip" 2>/dev/null | grep -q "dev br-" && falha "host sem rota para $ip pela ponte" || ok "host sem rota para $ip pela ponte"

echo "== sem internet (no namespace de rede do próprio Bastião)"
# Cada recusa tem um controle positivo numa rede comum: se o controle falhar, a recusa não prova nada.
if docker run --rm "$TESTE_IMAGEM" nc -z -w 3 1.1.1.1 80 >/dev/null 2>&1 &&
	docker run --rm "$TESTE_IMAGEM" nslookup -timeout=3 example.com >/dev/null 2>&1; then
	ok "controle: numa rede comum há internet (as recusas abaixo valem)"
else
	falha "controle: sem internet nem numa rede comum; as recusas abaixo não provam nada"
fi
recusa "sem conexão TCP para IP externo" docker run --rm --network "container:$CONTAINER" "$TESTE_IMAGEM" nc -z -w 3 1.1.1.1 80
recusa "sem resolver nome externo"       docker run --rm --network "container:$CONTAINER" "$TESTE_IMAGEM" nslookup -timeout=3 example.com
rotas=$(docker run --rm --network "container:$CONTAINER" "$TESTE_IMAGEM" ip route 2>/dev/null)
if [ -n "$rotas" ] && ! echo "$rotas" | grep -q '^default'; then ok "sem rota padrão (nem para o host)"; else falha "sem rota padrão ($rotas)"; fi

echo "== alcançável só de dentro da $REDE"
resp=$(docker run --rm --network "$REDE" "$TESTE_IMAGEM" wget -S -T 3 -O /dev/null "http://bastiao:$PORTA/" 2>&1)
echo "$resp" | grep -q "HTTP/1.1 404" && ok "container na $REDE chega na porta $PORTA (404 genérico)" || falha "container na $REDE chega na porta $PORTA"

echo "== endurecimento do container"
[ "$(inspecionar '{{.Config.User}}')" = "65532:65532" ] && ok "uid 65532" || falha "uid 65532"
[ "$(inspecionar '{{.HostConfig.ReadonlyRootfs}}')" = "true" ] && ok "raiz só leitura" || falha "raiz só leitura"
inspecionar '{{.HostConfig.CapDrop}}' | grep -q ALL && ok "cap_drop ALL" || falha "cap_drop ALL"
[ "$(inspecionar '{{len .HostConfig.CapAdd}}')" = "0" ] && ok "nenhuma capability adicionada" || falha "nenhuma capability adicionada"
inspecionar '{{.HostConfig.SecurityOpt}}' | grep -q no-new-privileges && ok "no-new-privileges" || falha "no-new-privileges"
[ "$(inspecionar '{{.HostConfig.Privileged}}')" = "false" ] && ok "não privilegiado" || falha "não privilegiado"
[ "$(inspecionar '{{.HostConfig.PidsLimit}}')" != "<nil>" ] && [ "$(inspecionar '{{.HostConfig.PidsLimit}}')" != "0" ] && ok "limite de processos" || falha "limite de processos"
[ "$(inspecionar '{{.HostConfig.Memory}}')" != "0" ] && ok "limite de memória" || falha "limite de memória"
inspecionar '{{range .Mounts}}{{.Source}} {{end}}' | grep -q docker.sock && falha "sem socket do Docker" || ok "sem socket do Docker"
recusa "imagem sem shell (/bin/sh)" docker exec "$CONTAINER" /bin/sh -c true
recusa "imagem sem busybox/wget"   docker exec "$CONTAINER" wget --help

echo "== administração só por docker exec"
saida=$(docker exec "$CONTAINER" /bastiao estado 2>&1)
echo "$saida" | grep -q '"banco": "ok"' && ok "estado responde pelo socket" || falha "estado responde pelo socket ($saida)"
echo "$saida" | grep -q '"socket_modo": "0600"' && ok "socket 0600" || falha "socket 0600"
recusa "socket recusa outro uid" docker exec -u 1234 "$CONTAINER" /bastiao estado

echo
echo "passou: $passou  falhou: $falhou"
if [ "$falhou" -eq 0 ]; then echo "isolamento: tudo passou"; else exit 1; fi
