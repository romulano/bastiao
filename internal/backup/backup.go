// Package backup gera e lê o arquivo de backup do Bastião: banco + chaves privadas do Bastião,
// cifrado com senha (scrypt + NaCl secretbox). Sem a senha, o arquivo não revela nada.
package backup

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/nacl/secretbox"
	"golang.org/x/crypto/scrypt"
)

const (
	magia       = "BASTIAO-BACKUP-1\n"
	tamSal      = 16
	tamNonce    = 24
	senhaMin    = 12
	scryptN     = 1 << 15
	scryptR     = 8
	scryptP     = 1
	limiteSaida = 512 << 20
)

// Conteudo é o que vai dentro do backup.
type Conteudo struct {
	Versao   int               `json:"versao"`
	CriadoEm time.Time         `json:"criado_em"`
	Banco    []byte            `json:"banco"`
	Chaves   map[string][]byte `json:"chaves"`
}

// ErrSenha indica senha errada ou arquivo adulterado.
var ErrSenha = errors.New("senha errada ou arquivo adulterado")

// ConferirSenha exige um mínimo de tamanho.
func ConferirSenha(senha []byte) error {
	if len(bytes.TrimSpace(senha)) < senhaMin {
		return fmt.Errorf("senha do backup precisa ter pelo menos %d caracteres", senhaMin)
	}
	return nil
}

func derivar(senha, sal []byte) (*[32]byte, error) {
	k, err := scrypt.Key(senha, sal, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return nil, err
	}
	var chave [32]byte
	copy(chave[:], k)
	clear(k)
	return &chave, nil
}

// Cifrar serializa e cifra o conteúdo com a senha.
func Cifrar(c Conteudo, senha []byte) ([]byte, error) {
	if err := ConferirSenha(senha); err != nil {
		return nil, err
	}
	claro, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	defer clear(claro)
	sal := make([]byte, tamSal)
	var nonce [tamNonce]byte
	if _, err := rand.Read(sal); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	chave, err := derivar(senha, sal)
	if err != nil {
		return nil, err
	}
	defer clear(chave[:])
	saida := append([]byte(magia), sal...)
	saida = append(saida, nonce[:]...)
	return secretbox.Seal(saida, claro, &nonce, chave), nil
}

// Decifrar lê o arquivo com a senha.
func Decifrar(dados, senha []byte) (Conteudo, error) {
	var c Conteudo
	if len(dados) > limiteSaida {
		return c, errors.New("arquivo de backup grande demais")
	}
	resto, ok := bytes.CutPrefix(dados, []byte(magia))
	if !ok || len(resto) < tamSal+tamNonce+secretbox.Overhead {
		return c, errors.New("não é um backup do Bastião")
	}
	sal, nonceB, selado := resto[:tamSal], resto[tamSal:tamSal+tamNonce], resto[tamSal+tamNonce:]
	chave, err := derivar(senha, sal)
	if err != nil {
		return c, err
	}
	defer clear(chave[:])
	claro, ok := secretbox.Open(nil, selado, (*[tamNonce]byte)(nonceB), chave)
	if !ok {
		return c, ErrSenha
	}
	defer clear(claro)
	if err := json.Unmarshal(claro, &c); err != nil {
		return c, fmt.Errorf("conteúdo do backup: %w", err)
	}
	if c.Versao != 1 || len(c.Banco) == 0 || len(c.Chaves["atual.chave"]) == 0 {
		return c, errors.New("backup incompleto")
	}
	return c, nil
}
