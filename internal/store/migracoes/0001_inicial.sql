-- Modelo de dados do PLANO §9. Só dados públicos: nada de conteúdo, chave privada ou pedido.

CREATE TABLE servicos (
    nome        TEXT PRIMARY KEY CHECK (length(nome) BETWEEN 2 AND 40 AND nome NOT GLOB '*[^a-z0-9-]*' AND nome GLOB '[a-z0-9]*' AND nome <> 'bastiao'),
    endereco    TEXT NOT NULL,
    criado_em   TEXT NOT NULL,
    revogado_em TEXT
) STRICT;

-- Uma linha por chave pública: mais de uma válida ao mesmo tempo só durante a troca de chave.
CREATE TABLE chaves (
    id           INTEGER PRIMARY KEY,
    servico      TEXT NOT NULL REFERENCES servicos (nome),
    publica      BLOB NOT NULL UNIQUE CHECK (length(publica) = 32),
    valida_desde TEXT NOT NULL,
    revogada_em  TEXT
) STRICT;
CREATE INDEX chaves_servico ON chaves (servico);

-- Catálogo de operações que cada destino aceita.
CREATE TABLE operacoes (
    destino      TEXT NOT NULL REFERENCES servicos (nome),
    nome         TEXT NOT NULL CHECK (length(nome) BETWEEN 1 AND 64 AND nome NOT GLOB '*[^a-z0-9_.-]*'),
    janela_s     INTEGER NOT NULL DEFAULT 300 CHECK (janela_s BETWEEN 1 AND 86400),
    limite_bytes INTEGER NOT NULL DEFAULT 1048576 CHECK (limite_bytes BETWEEN 1 AND 16777216),
    PRIMARY KEY (destino, nome)
) STRICT;

-- Matriz origem -> destino -> operação. Ausência de linha = negado.
CREATE TABLE permissoes (
    origem       TEXT NOT NULL REFERENCES servicos (nome),
    destino      TEXT NOT NULL,
    operacao     TEXT NOT NULL,
    concedida_em TEXT NOT NULL,
    PRIMARY KEY (origem, destino, operacao),
    FOREIGN KEY (destino, operacao) REFERENCES operacoes (destino, nome)
) STRICT;

-- Auditoria encadeada: cada linha carrega o hash da anterior. Nunca guarda conteúdo.
CREATE TABLE auditoria (
    seq           INTEGER PRIMARY KEY,
    em            TEXT NOT NULL,
    evento        TEXT NOT NULL,
    de            TEXT,
    para          TEXT,
    operacao      TEXT,
    id_pedido     TEXT,
    resultado     TEXT NOT NULL,
    hash_anterior BLOB NOT NULL,
    hash          BLOB NOT NULL
) STRICT;
