# syntax=docker/dockerfile:1
# Imagens sobre scratch (sem shell, sem pacotes, sem arquivos do sistema), uid 65532:
#   target "bastiao" (padrão)  o Bastião
#   target "exemplo"           serviço de demonstração do SDK (teste de ponta a ponta)

FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS construcao
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY pkg ./pkg
ARG VERSAO=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X bastiao/internal/versao.Versao=${VERSAO}" \
      -o /out/bastiao ./cmd/bastiao \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/exemplo ./cmd/exemplo
# Pastas que os volumes e tmpfs vão ocupar, já com dono e permissão certos: um volume novo herda
# isso da imagem.
RUN mkdir -p /out/raiz/dados /out/raiz/chaves /out/raiz/run/bastiao /out/raiz/tmp \
 && chmod 0700 /out/raiz/dados /out/raiz/chaves /out/raiz/run/bastiao \
 && chmod 1777 /out/raiz/tmp

FROM scratch AS exemplo
COPY --from=construcao --chown=65532:65532 /out/raiz/dados /dados
COPY --from=construcao --chown=65532:65532 /out/raiz/tmp /tmp
COPY --from=construcao /out/exemplo /exemplo
USER 65532:65532
ENTRYPOINT ["/exemplo"]
CMD ["servir"]

FROM scratch AS bastiao
COPY --from=construcao --chown=65532:65532 /out/raiz/ /
COPY --from=construcao /out/bastiao /bastiao
USER 65532:65532
ENTRYPOINT ["/bastiao"]
CMD ["servir"]
