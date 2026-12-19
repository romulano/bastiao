// Package versao guarda a versão gravada no binário durante o build (-ldflags -X).
package versao

// Versao é substituída no build: -X bastiao/internal/versao.Versao=<valor>.
var Versao = "dev"
