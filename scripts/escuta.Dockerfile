# Imagem só de teste: tcpdump para provar que nada trafega em claro na rede do Bastião.
FROM alpine:3.23
RUN apk add --no-cache tcpdump
ENTRYPOINT ["tcpdump"]
