package keenetic

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/nightyshell/router-toolkit/internal/textx"
)

// NdmcSession выполняет несколько команд CLI в ОДНОМ сеансе ndmc (без -c, команды подаются в stdin построчно),
// чтобы команды подрежима (например, `action start …` внутри `schedule <имя>`) видели свой контекст.
// Работа ndmc со stdin без терминала на KeeneticOS 5.1 не проверена. Каждая команда проверяется: без переводов строк.
func NdmcSession(ctx context.Context, cmds []string) (string, error) {
	for _, c := range cmds {
		if strings.ContainsAny(c, "\r\n") || strings.TrimSpace(c) == "" {
			return "", fmt.Errorf("недопустимая команда")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ndmc")
	cmd.Stdin = strings.NewReader(strings.Join(cmds, "\n") + "\nexit\n")
	out, err := cmd.CombinedOutput()
	return textx.CleanCLI(string(out)), err
}
