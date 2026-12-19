// Comando bastiao: binário único do Bastião.
//
// Servidor e comandos locais:
//
//	bastiao servir                          sobe o servidor (API na bastiao_net + socket administrativo)
//	bastiao gerar-chave --saida <arquivo>   gera um par de chaves (para um serviço) e imprime a pública
//	bastiao restaurar <arquivo>             restaura um backup (senha pela entrada padrão)
//	bastiao versao
//
// Administração (falam com o servidor pelo socket; use com docker exec):
//
//	bastiao saude | estado
//	bastiao chave publica|preparar|promover|descartar
//	bastiao servico cadastrar|listar|chave-adicionar|chave-revogar|endereco|revogar
//	bastiao operacao declarar|remover|listar
//	bastiao permissao conceder|revogar|listar
//	bastiao auditoria [ultimas N] | verificar
//	bastiao backup                          (senha pela entrada padrão; backup na saída padrão)
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"bastiao/internal/admin"
	"bastiao/internal/config"
	"bastiao/internal/versao"
)

// comandosAdmin são os grupos encaminhados ao servidor pelo socket.
var comandosAdmin = map[string]bool{
	"saude": true, "estado": true, "chave": true, "servico": true,
	"operacao": true, "permissao": true, "auditoria": true,
}

func main() {
	os.Exit(executar(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func executar(args []string, entrada io.Reader, saida, erros io.Writer) int {
	if len(args) == 0 {
		ajuda(erros)
		return 2
	}
	switch cmd := args[0]; {
	case cmd == "servir":
		return servir(erros)
	case cmd == "gerar-chave":
		return gerarChave(args[1:], saida, erros)
	case cmd == "restaurar":
		return restaurar(args[1:], entrada, saida, erros)
	case cmd == "backup":
		return fazerBackup(entrada, saida, erros)
	case cmd == "versao":
		fmt.Fprintln(saida, versao.Versao)
		return 0
	case cmd == "ajuda" || cmd == "-h" || cmd == "--help":
		ajuda(saida)
		return 0
	case cmd == "saude":
		return comandoAdmin(cmd, args[1:], io.Discard, erros)
	case comandosAdmin[cmd]:
		return comandoAdmin(cmd, args[1:], saida, erros)
	}
	fmt.Fprintf(erros, "comando desconhecido: %q\n\n", args[0])
	ajuda(erros)
	return 2
}

func ajuda(w io.Writer) {
	fmt.Fprint(w, `uso: bastiao <comando>

Servidor e comandos locais
  servir                                   sobe o servidor
  gerar-chave --saida <arquivo>            gera um par de chaves e imprime a pública
  restaurar <arquivo> [--forcar]           restaura um backup (senha na entrada padrão)
  versao                                   mostra a versão

Administração (docker exec bastiao /bastiao ...)
  saude                                    sai com 0 se o servidor responde
  estado                                   estado do servidor
  chave publica                            públicas do Bastião (para configurar os serviços)
  chave preparar|promover|descartar        troca da chave do Bastião sem parar nada
  servico cadastrar <nome> --chave <pública> --endereco <http://nome:porta>
  servico listar
  servico chave-adicionar <nome> <pública>
  servico chave-revogar <nome> <pública ou impressão>
  servico endereco <nome> <http://nome:porta>
  servico revogar <nome>
  operacao declarar <destino> <operação> [--janela 5m] [--limite 1048576]
  operacao remover <destino> <operação>
  operacao listar
  permissao conceder <origem> <destino> <operação>
  permissao revogar <origem> <destino> <operação>
  permissao listar
  auditoria [ultimas <n>]                  últimas linhas da auditoria
  auditoria verificar                      confere a cadeia de hash inteira
  backup                                   senha na entrada padrão, backup cifrado na saída padrão
`)
}

func executarAdmin(comando string, args []string) (json.RawMessage, error) {
	cfg, err := config.Carregar(os.Getenv)
	if err != nil {
		return nil, err
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelar()
	return admin.Executar(ctx, cfg.Socket, comando, args)
}

func comandoAdmin(comando string, args []string, saida, erros io.Writer) int {
	dados, err := executarAdmin(comando, args)
	if err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	var texto string
	if json.Unmarshal(dados, &texto) == nil {
		fmt.Fprintln(saida, texto)
		return 0
	}
	var bonito bytes.Buffer
	if json.Indent(&bonito, dados, "", "  ") == nil {
		dados = bonito.Bytes()
	}
	fmt.Fprintln(saida, string(dados))
	return 0
}

// lerSenha lê a primeira linha da entrada padrão.
func lerSenha(entrada io.Reader) ([]byte, error) {
	linha, err := bufio.NewReader(io.LimitReader(entrada, 4096)).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return nil, err
	}
	return bytes.TrimRight(linha, "\r\n"), nil
}

func fazerBackup(entrada io.Reader, saida, erros io.Writer) int {
	senha, err := lerSenha(entrada)
	if err != nil {
		fmt.Fprintln(erros, "erro: ler senha:", err)
		return 1
	}
	dados, err := executarAdmin("backup", []string{string(senha)})
	clear(senha)
	if err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	var r struct{ Arquivo string }
	if err := json.Unmarshal(dados, &r); err != nil {
		fmt.Fprintln(erros, "erro: resposta do servidor:", err)
		return 1
	}
	b, err := base64.StdEncoding.DecodeString(r.Arquivo)
	if err != nil {
		fmt.Fprintln(erros, "erro: resposta do servidor:", err)
		return 1
	}
	if _, err := saida.Write(b); err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	return 0
}
