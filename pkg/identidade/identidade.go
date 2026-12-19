// Package identidade cuida do par de chaves de cada participante (Bastião e serviços): X25519,
// usado com NaCl box. A pública circula como texto "bastiao1:<base64url>"; a privada fica num
// arquivo 0600 que nunca sai de quem é dono.
package identidade

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Tamanho de cada chave, em bytes.
const Tamanho = 32

const (
	prefixoPublica = "bastiao1:"
	prefixoPrivada = "bastiao1-privada:"
	limiteArquivo  = 256
)

// Publica é uma chave pública X25519.
type Publica [Tamanho]byte

// Privada é uma chave privada X25519.
type Privada [Tamanho]byte

var b64 = base64.RawURLEncoding

// Gerar cria um par novo com crypto/rand.
func Gerar() (Publica, Privada, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return Publica{}, Privada{}, fmt.Errorf("gerar chave: %w", err)
	}
	var priv Privada
	var pub Publica
	copy(priv[:], k.Bytes())
	copy(pub[:], k.PublicKey().Bytes())
	return pub, priv, nil
}

// Publica deriva a chave pública da privada.
func (p *Privada) Publica() (Publica, error) {
	k, err := ecdh.X25519().NewPrivateKey(p[:])
	if err != nil {
		return Publica{}, err
	}
	var pub Publica
	copy(pub[:], k.PublicKey().Bytes())
	return pub, nil
}

// Zerar apaga a chave da memória (melhor esforço).
func (p *Privada) Zerar() { clear(p[:]) }

// String devolve a forma textual: bastiao1:<base64url sem padding>.
func (p Publica) String() string { return prefixoPublica + b64.EncodeToString(p[:]) }

// Impressao é um resumo curto e estável da chave, para logs e comandos (16 hex).
func (p Publica) Impressao() string {
	s := sha256.Sum256(p[:])
	return hex.EncodeToString(s[:8])
}

// LerPublica interpreta a forma textual, recusando qualquer variação.
func LerPublica(s string) (Publica, error) {
	var pub Publica
	resto, ok := strings.CutPrefix(strings.TrimSpace(s), prefixoPublica)
	if !ok {
		return pub, errors.New("chave pública sem o prefixo bastiao1")
	}
	b, err := b64.Strict().DecodeString(resto)
	if err != nil || len(b) != Tamanho {
		return pub, errors.New("chave pública inválida")
	}
	copy(pub[:], b)
	if pub == (Publica{}) {
		return pub, errors.New("chave pública zerada")
	}
	return pub, nil
}

// LerPublicas interpreta uma lista separada por vírgula (troca de chave com sobreposição).
func LerPublicas(s string) ([]Publica, error) {
	var lista []Publica
	for _, parte := range strings.Split(s, ",") {
		if strings.TrimSpace(parte) == "" {
			continue
		}
		p, err := LerPublica(parte)
		if err != nil {
			return nil, err
		}
		lista = append(lista, p)
	}
	if len(lista) == 0 {
		return nil, errors.New("nenhuma chave pública informada")
	}
	return lista, nil
}

// SalvarPrivada grava a privada num arquivo novo com permissão 0600. Nunca sobrescreve.
func SalvarPrivada(caminho string, p *Privada) error {
	f, err := os.OpenFile(caminho, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- caminho da configuração local de quem chama
	if err != nil {
		return fmt.Errorf("criar arquivo da chave: %w", err)
	}
	conteudo := prefixoPrivada + b64.EncodeToString(p[:]) + "\n"
	if _, err := f.WriteString(conteudo); err != nil {
		_ = f.Close()
		_ = os.Remove(caminho)
		return fmt.Errorf("gravar chave: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(caminho)
		return err
	}
	return f.Close()
}

// LerPrivada lê o arquivo da privada. Recusa arquivo legível por grupo ou outros.
func LerPrivada(caminho string) (Privada, error) {
	var p Privada
	f, err := os.Open(caminho) // #nosec G304 -- caminho da configuração local de quem chama
	if err != nil {
		return p, fmt.Errorf("abrir chave privada: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return p, err
	}
	if !info.Mode().IsRegular() {
		return p, fmt.Errorf("chave privada %s não é um arquivo comum", caminho)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return p, fmt.Errorf("chave privada %s com permissão %04o: precisa ser 0600", caminho, perm)
	}
	bruto, err := io.ReadAll(io.LimitReader(f, limiteArquivo))
	if err != nil {
		return p, err
	}
	defer clear(bruto)
	resto, ok := strings.CutPrefix(strings.TrimSpace(string(bruto)), prefixoPrivada)
	if !ok {
		return p, fmt.Errorf("chave privada %s em formato desconhecido", caminho)
	}
	b, err := b64.Strict().DecodeString(resto)
	if err != nil || len(b) != Tamanho {
		return p, fmt.Errorf("chave privada %s inválida", caminho)
	}
	copy(p[:], b)
	clear(b)
	return p, nil
}

// Garantir lê a privada em caminho; se o arquivo não existir, gera um par e grava.
// Devolve a privada, a pública e se gerou agora.
func Garantir(caminho string) (Privada, Publica, bool, error) {
	if _, err := os.Lstat(caminho); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(caminho), 0o700); err != nil {
			return Privada{}, Publica{}, false, err
		}
		pub, priv, err := Gerar()
		if err != nil {
			return Privada{}, Publica{}, false, err
		}
		if err := SalvarPrivada(caminho, &priv); err != nil {
			return Privada{}, Publica{}, false, err
		}
		return priv, pub, true, nil
	}
	priv, err := LerPrivada(caminho)
	if err != nil {
		return Privada{}, Publica{}, false, err
	}
	pub, err := priv.Publica()
	if err != nil {
		return Privada{}, Publica{}, false, err
	}
	return priv, pub, false, nil
}
