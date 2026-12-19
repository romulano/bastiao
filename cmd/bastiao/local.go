package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"bastiao/internal/backup"
	"bastiao/internal/chaves"
	"bastiao/internal/config"
	"bastiao/internal/store"
	"bastiao/pkg/identidade"
)

// gerarChave cria um par de chaves num arquivo novo (0600) e imprime a pública.
func gerarChave(args []string, saida, erros io.Writer) int {
	fs := novoFlagSet()
	caminho := fs.String("saida", "", "")
	if err := fs.Parse(args); err != nil || *caminho == "" || fs.NArg() != 0 {
		fmt.Fprintln(erros, "uso: bastiao gerar-chave --saida <arquivo>")
		return 2
	}
	if err := os.MkdirAll(filepath.Dir(*caminho), 0o700); err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	pub, priv, err := identidade.Gerar()
	if err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	defer priv.Zerar()
	if err := identidade.SalvarPrivada(*caminho, &priv); err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	fmt.Fprintln(saida, pub.String())
	return 0
}

// restaurar grava o conteúdo de um backup nas pastas de dados e chaves. Roda com o servidor
// parado (docker compose run). Recusa sobrescrever sem --forcar.
func restaurar(args []string, entrada io.Reader, saida, erros io.Writer) int {
	fs := novoFlagSet()
	forcar := fs.Bool("forcar", false, "")
	var arquivo string
	resto := args
	if len(resto) > 0 && resto[0] != "--forcar" {
		arquivo, resto = resto[0], resto[1:]
	}
	if err := fs.Parse(resto); err != nil || fs.NArg() > 1 {
		fmt.Fprintln(erros, "uso: bastiao restaurar <arquivo> [--forcar]  (senha na entrada padrão)")
		return 2
	}
	if arquivo == "" && fs.NArg() == 1 {
		arquivo = fs.Arg(0)
	}
	if arquivo == "" {
		fmt.Fprintln(erros, "uso: bastiao restaurar <arquivo> [--forcar]  (senha na entrada padrão)")
		return 2
	}
	if err := restaurarDe(arquivo, *forcar, entrada); err != nil {
		fmt.Fprintln(erros, "erro:", err)
		return 1
	}
	fmt.Fprintln(saida, "backup restaurado; suba o Bastião normalmente")
	return 0
}

func restaurarDe(arquivo string, forcar bool, entrada io.Reader) error {
	cfg, err := config.Carregar(os.Getenv)
	if err != nil {
		return err
	}
	senha, err := lerSenha(entrada)
	if err != nil {
		return fmt.Errorf("ler senha: %w", err)
	}
	defer clear(senha)
	dados, err := os.ReadFile(arquivo) // #nosec G304 G703 -- arquivo indicado pelo operador num 'docker run' local; nunca vem da rede
	if err != nil {
		return err
	}
	c, err := backup.Decifrar(dados, senha)
	if err != nil {
		return err
	}
	defer func() {
		for _, b := range c.Chaves {
			clear(b)
		}
	}()

	banco := filepath.Join(cfg.Dados, store.ArquivoBanco)
	alvos := []string{banco, banco + "-wal", banco + "-shm"}
	for _, nome := range chaves.NomesDeArquivo {
		alvos = append(alvos, filepath.Join(cfg.Chaves, nome))
	}
	for _, alvo := range alvos {
		if _, err := os.Lstat(alvo); err == nil {
			if !forcar {
				return fmt.Errorf("%s já existe (use --forcar para sobrescrever)", alvo)
			}
			if err := os.Remove(alvo); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := escreverNovo(banco, c.Banco); err != nil {
		return err
	}
	for _, nome := range chaves.NomesDeArquivo {
		if b, ok := c.Chaves[nome]; ok {
			if err := escreverNovo(filepath.Join(cfg.Chaves, nome), b); err != nil {
				return err
			}
		}
	}
	// confere que a chave restaurada é legível
	if _, err := identidade.LerPrivada(filepath.Join(cfg.Chaves, "atual.chave")); err != nil {
		return fmt.Errorf("chave restaurada inválida: %w", err)
	}
	return nil
}

func escreverNovo(caminho string, dados []byte) error {
	f, err := os.OpenFile(caminho, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- caminhos fixos nas pastas da configuração
	if err != nil {
		return err
	}
	if _, err := f.Write(dados); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
