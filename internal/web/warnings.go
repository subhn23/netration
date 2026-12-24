package web

import (
	"context"
	"fmt"
	"log/slog"

	"netration/internal/quota"
)

// Users are warned by email when they pass these shares of a quota, in percent.
var warnLevels = []int{100, 95, 80}

// warnUsers emails those with an address who are running out of data, once for
// each level in a period. It needs only the mail server from the alert settings.
func (a *Admin) warnUsers(ctx context.Context, c Alerts) {
	if c.SMTPHost == "" || c.From == "" {
		return
	}
	users, err := a.Sessions.Store.Users(ctx)
	if err != nil {
		slog.Warn("could not check quotas for warnings", "err", err)
		return
	}
	brand := loadBrand(ctx, a.Sessions.Store).Name
	for _, u := range users {
		if u.Email == "" || !u.Enabled || u.Expired(a.now()) {
			continue
		}
		st, err := a.Sessions.Status(ctx, u)
		if err != nil {
			slog.Warn("could not check quotas for warnings", "err", err)
			return
		}
		period := quota.PeriodStart(u.Group.Period, a.now())
		for _, q := range []struct {
			kind, name  string
			used, total uint64
		}{
			{"internet", "internet", st.Used, st.Total},
			{"local", "local network", st.LocalUsed, u.Group.LocalQuotaBytes},
		} {
			if q.total == 0 || (q.kind == "local" && !st.HasLocal) {
				continue
			}
			level := 0
			for _, l := range warnLevels {
				if float64(q.used) >= float64(q.total)*float64(l)/100 {
					level = l
					break
				}
			}
			sent, err := a.Sessions.Store.Warned(ctx, u.ID, q.kind, period)
			if err != nil || level <= sent {
				continue
			}
			text := fmt.Sprintf("You have used %d%% of your %s data: %s of %s.", level, q.name, bytesText(q.used), bytesText(q.total))
			if level == 100 {
				text = fmt.Sprintf("You have used all of your %s data (%s).", q.name, bytesText(q.total))
			}
			text += fmt.Sprintf("\nIt starts afresh on %s.", st.Resets.Format("02 Jan 2006 15:04"))
			to := c
			to.To = u.Email
			if err := sendMail(ctx, to, brand+": your data allowance", text); err != nil {
				slog.Warn("could not send a quota warning", "user", u.Username, "err", err)
				continue // try again next time
			}
			if err := a.Sessions.Store.SetWarned(ctx, u.ID, q.kind, period, level); err != nil {
				slog.Warn("could not record a quota warning", "err", err)
			}
		}
	}
}
