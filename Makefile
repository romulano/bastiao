# Tudo roda em container: o host só precisa de Docker e make.

SHELL := /bin/bash

GO_IMAGEM   := golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.11.0
GOSEC       := github.com/securego/gosec/v2/cmd/gosec@v2.30.0
FUZZTIME    ?= 30s
BACKUP      ?= bastiao-$(shell date +%Y%m%d-%H%M%S).backup
CACHE       := $(HOME)/.cache/bastiao-go
UID_GID     := $(shell id -u):$(shell id -g)
GO          := docker run --rm -u $(UID_GID) -v $(CURDIR):/src -v $(CACHE):/cache \
               -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e GOPATH=/cache/gopath \
               -e HOME=/tmp -w /src $(GO_IMAGEM)

.PHONY: ajuda dependencias formato vet staticcheck teste vulnerabilidades gosec fuzz verificar e2e imagem subir parar logs estado isolamento backup

ajuda:
	@echo "make verificar        formato + vet + staticcheck + testes (-race) + govulncheck + gosec, em container"
	@echo "make teste            só os testes"
	@echo "make gosec            análise de segurança estática (gosec)"
	@echo "make fuzz             fuzz do envelope e da chave pública (FUZZTIME=30s cada)"
	@echo "make e2e              ponta a ponta em Docker: Bastião + 2 serviços, escuta da rede, troca de chave, backup"
	@echo "make imagem           constrói a imagem bastiao"
	@echo "make subir            sobe o Bastião (sem porta no host, só na bastiao_net)"
	@echo "make estado           mostra o estado pelo socket administrativo"
	@echo "make isolamento       prova que o Bastião está isolado (precisa estar de pé)"
	@echo "make logs             acompanha os logs"
	@echo "make backup           backup cifrado (pede a senha) em ./$(BACKUP)"
	@echo "make parar            derruba o Bastião (volumes ficam)"

$(CACHE):
	@mkdir -p $(CACHE)

dependencias: $(CACHE)
	$(GO) go mod tidy

formato: $(CACHE)
	@out=$$($(GO) gofmt -l cmd internal pkg); if [ -n "$$out" ]; then echo "fora do gofmt:"; echo "$$out"; exit 1; fi

vet: $(CACHE)
	$(GO) go vet ./...

staticcheck: $(CACHE)
	$(GO) go run $(STATICCHECK) ./...

teste: $(CACHE)
	$(GO) go test -race -count=1 ./...

vulnerabilidades: $(CACHE)
	$(GO) go run $(GOVULNCHECK) ./...

gosec: $(CACHE)
	$(GO) go run $(GOSEC) -quiet ./...

fuzz: $(CACHE)
	$(GO) go test -run '^$$' -fuzz '^FuzzAbrir$$' -fuzztime $(FUZZTIME) ./pkg/envelope
	$(GO) go test -run '^$$' -fuzz '^FuzzLerPublica$$' -fuzztime $(FUZZTIME) ./pkg/identidade

verificar: formato vet staticcheck teste vulnerabilidades gosec
	@echo "verificar: tudo passou"

imagem:
	docker compose build

subir:
	docker compose up -d --build --wait

parar:
	docker compose down

logs:
	docker compose logs -f --tail=100

estado:
	docker exec bastiao /bastiao estado

isolamento:
	scripts/provar-isolamento.sh

e2e:
	scripts/teste-ponta-a-ponta.sh

backup:
	@umask 077; read -rsp "senha do backup (mín. 12): " s; echo; \
	printf '%s\n' "$$s" | docker exec -i bastiao /bastiao backup > $(BACKUP) && echo "backup em $(BACKUP)"
