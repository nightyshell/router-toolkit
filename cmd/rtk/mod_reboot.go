//go:build !no_router

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/nightyshell/router-toolkit/internal/core"
	"github.com/nightyshell/router-toolkit/internal/keenetic"
	"github.com/nightyshell/router-toolkit/internal/menu"
	"github.com/nightyshell/router-toolkit/internal/reboot"
	"github.com/nightyshell/router-toolkit/internal/rlog"
)

type rebootMod struct{}

func init() { core.Register(rebootMod{}) }

func (rebootMod) Name() string                           { return "reboot" }
func (rebootMod) Start(context.Context, *core.Env) error { return nil }

func (rebootMod) Commands() []core.Command {
	return []core.Command{
		{Name: "schedule", Label: "Автоперезагрузка", Help: "настроить, изменить, выключить или удалить перезагрузку роутера по расписанию", TG: true, Admin: true, Menu: menu.Control, Run: cmdRebootSchedule},
	}
}

func readRebootState(ctx context.Context) reboot.State {
	schedJSON, _ := keenetic.New().Raw("schedule")
	running, _ := keenetic.Ndmc(ctx, "show running-config")
	return reboot.ParseConfig(schedJSON, running)
}

func cmdRebootSchedule(ctx context.Context, env *core.Env, a []string) error {
	st := readRebootState(ctx)

	// CLI-вызов: `rtk reboot schedule 03:30 будни` / `disable` / `enable` / `delete` / `status`
	if len(a) > 0 {
		switch strings.ToLower(a[0]) {
		case "status":
			fmt.Fprintln(env.Out, st.Summary())
			return nil
		case "disable":
			return applyRebootCmds(ctx, env, "disable", reboot.DisableCommands())
		case "enable":
			return applyRebootCmds(ctx, env, "enable", reboot.EnableCommands())
		case "delete":
			return applyRebootCmds(ctx, env, "delete", reboot.DeleteCommands())
		default:
			h, m, err := reboot.ParseTime(a[0])
			if err != nil {
				return err
			}
			days := "*"
			if len(a) > 1 {
				days, err = reboot.ParseDays(strings.Join(a[1:], " "))
				if err != nil {
					return err
				}
			}
			cmds, err := reboot.SetCommands(reboot.Plan{Hour: h, Min: m, Days: days}, st.Exists)
			if err != nil {
				return err
			}
			return applyRebootCmds(ctx, env, fmt.Sprintf("set %02d:%02d %s", h, m, days), cmds)
		}
	}

	var ch []core.Choice
	if st.Exists {
		ch = append(ch, core.Choice{ID: "edit", Label: "✏️ Изменить время / дни"})
		if st.Attached {
			ch = append(ch, core.Choice{ID: "disable", Label: "⏸ Выключить (оставить расписание)"})
		} else {
			ch = append(ch, core.Choice{ID: "enable", Label: "▶️ Включить снова"})
		}
		ch = append(ch, core.Choice{ID: "delete", Label: "🗑 Удалить расписание", Danger: true})
	} else {
		ch = append(ch, core.Choice{ID: "edit", Label: "🕒 Настроить расписание"})
	}
	act, err := env.UI.Choose(ctx, "🔄 "+st.Summary()+"\n\nℹ️ Команды выполняются через ndmc (на прошивке 5.1 не проверено).", ch)
	if err != nil {
		return err
	}
	switch act {
	case "disable":
		return applyRebootCmds(ctx, env, "disable", reboot.DisableCommands())
	case "enable":
		return applyRebootCmds(ctx, env, "enable", reboot.EnableCommands())
	case "delete":
		ok, err := env.UI.Confirm(ctx, "Удалить расписание перезагрузки «"+reboot.SchedName+"»?", reboot.SchedName)
		if err != nil || !ok {
			return core.ErrCancelled
		}
		return applyRebootCmds(ctx, env, "delete", reboot.DeleteCommands())
	case "edit":
		tPick, err := env.UI.Choose(ctx, "Выберите время перезагрузки (или задайте любое командой /reboot schedule ЧЧ:ММ дни):", []core.Choice{
			{ID: "02:00", Label: "02:00"},
			{ID: "03:00", Label: "03:00"},
			{ID: "03:30", Label: "03:30"},
			{ID: "04:00", Label: "04:00"},
			{ID: "04:30", Label: "04:30"},
			{ID: "05:00", Label: "05:00"},
		})
		if err != nil {
			return err
		}
		dPick, err := env.UI.Choose(ctx, "Выберите дни перезагрузки:", []core.Choice{
			{ID: "*", Label: "Каждый день"},
			{ID: "1,2,3,4,5", Label: "По будням (пн–пт)"},
			{ID: "0,6", Label: "По выходным (сб, вс)"},
			{ID: "0", Label: "Раз в неделю (вс)"},
			{ID: "0,3", Label: "Два раза в неделю (ср, вс)"},
		})
		if err != nil {
			return err
		}
		h, m, err := reboot.ParseTime(tPick)
		if err != nil {
			return err
		}
		p := reboot.Plan{Hour: h, Min: m, Days: dPick}
		cmds, err := reboot.SetCommands(p, st.Exists)
		if err != nil {
			return err
		}
		ok, err := env.UI.Confirm(ctx, fmt.Sprintf("Включить перезагрузку роутера в %s (%s)?\n\nКоманды:\n%s",
			p.TimeText(), reboot.DaysText(p.Days), strings.Join(cmds, "\n")), p.TimeText())
		if err != nil || !ok {
			return core.ErrCancelled
		}
		return applyRebootCmds(ctx, env, fmt.Sprintf("set %s %s", p.TimeText(), p.Days), cmds)
	}
	return nil
}

func applyRebootCmds(ctx context.Context, env *core.Env, desc string, cmds []string) error {
	rlog.PersistEvent("reboot schedule (%s): %d команд", desc, len(cmds))
	out, err := keenetic.NdmcSession(ctx, cmds)
	if err != nil {
		return fmt.Errorf("роутер отклонил команды (%v): %s", err, out)
	}
	fmt.Fprintf(env.Out, "✅ Расписание перезагрузки обновлено (%s).\n", desc)
	return nil
}
