package health

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/schema"
	"go.laravel.com/storage"

	"github.com/jonytonet/laravel-go-ptah"
)

const (
	slowDatabase    = 500 * time.Millisecond
	leastFree       = 10 // percent of the disk
	certificateDays = 15
	webhooksTable   = "ptah_webhook_deliveries"
)

// own are the checks of the plugin. The schedule is not here: it is a line of
// the table that only a scheduled run brings up to date.
func (p *Plugin) own() []check {
	return []check{
		{"database", p.say("Database", "Banco de dados"), "bx bx-data", p.database},
		{"queue", p.say("Queue", "Fila"), "bx bx-list-ul", p.queue},
		{"disk", p.say("Disk space", "Espaço em disco"), "bx bx-hdd", p.disk},
		{"storage", p.say("Files", "Arquivos"), "bx bx-file", p.storage},
		{"cache", "Cache", "bx bx-chip", p.cache},
		{"migrations", p.say("Migrations", "Migrações"), "bx bx-git-branch", p.migrations},
		{"debug", p.say("Debug mode", "Modo debug"), "bx bx-bug", p.debug},
		{"certificate", p.say("Certificate", "Certificado"), "bx bx-lock-alt", p.certificate},
		{"webhooks", "Webhooks", "bx bx-broadcast", p.webhooks},
	}
}

func (p *Plugin) database(ctx context.Context) (answer, error) {
	// The first one may open the connection, which is not what a page waits for.
	if _, err := db.Exec(ctx, "select 1"); err != nil {
		return answer{}, err
	}
	started := time.Now()
	if _, err := db.Exec(ctx, "select 1"); err != nil {
		return answer{}, err
	}
	took := time.Since(started)
	value := fmt.Sprintf("%d ms", took.Milliseconds())
	if took > slowDatabase {
		return answer{value: value}, problem(fmt.Sprintf(p.say("It took %d ms to answer.", "Levou %d ms para responder."), took.Milliseconds()))
	}
	return answer{value, fmt.Sprintf(p.say("It answered in %d ms.", "Respondeu em %d ms."), took.Milliseconds())}, nil
}

func (p *Plugin) queue(ctx context.Context) (answer, error) {
	cfg, now := config.From(ctx).Queue, date.Now(ctx).UTC()
	conn := cfg.Connections[cfg.Default]
	waiting, value, well := 0, "0", p.say("No job is late.", "Nenhuma tarefa atrasada.")
	switch conn.Driver {
	case "sync", "discard":
		value, well = "–", p.say("This connection keeps no jobs.", "Esta conexão não guarda tarefas.")
	case "database":
		// By the time a job could start: the framework tells when it was sent,
		// and a delayed job is not late.
		at := ctx
		if conn.Connection != "" {
			at = db.Connection(ctx, conn.Connection)
		}
		var err error
		if waiting, err = db.Table(orDefault(conn.Table, "jobs")).WhereNull("reserved_at").WhereLt("available_at", now.Add(-late)).Count(at); err != nil {
			return answer{}, err
		}
	default:
		sizes, known, err := queue.From(ctx).Sizes(ctx, cfg.Default, "")
		if err != nil {
			return answer{}, err
		}
		if !known || sizes.Pending > 0 && sizes.OldestPending.IsZero() {
			value, well = "–", p.say("This connection does not tell for how long a job waits.", "Esta conexão não informa há quanto tempo uma tarefa espera.")
		} else if !sizes.OldestPending.IsZero() && now.Sub(sizes.OldestPending) > late {
			waiting = int(sizes.Pending)
		}
	}
	var wrong []string
	total := waiting
	if waiting > 0 {
		wrong = append(wrong, fmt.Sprintf(p.say("%d waiting for more than 10 minutes: is the worker on?", "%d esperando há mais de 10 minutos: o worker está ligado?"), waiting))
	}
	if !cfg.Failed.Discard {
		at := ctx
		if cfg.Failed.Connection != "" {
			at = db.Connection(ctx, cfg.Failed.Connection)
		}
		table := orDefault(cfg.Failed.Table, "failed_jobs")
		if exists, err := schema.HasTable(at, table); err != nil {
			return answer{}, err
		} else if exists {
			failed, err := db.Table(table).Where("failed_at", ">=", now.Add(-24*time.Hour)).Count(at)
			if err != nil {
				return answer{}, err
			}
			if failed > 0 {
				total += failed
				wrong = append(wrong, fmt.Sprintf(p.say("%d failed in the last 24 hours.", "%d com falha nas últimas 24 horas."), failed))
			}
		}
	}
	if len(wrong) > 0 {
		return answer{value: strconv.Itoa(total)}, problem(strings.Join(wrong, " "))
	}
	return answer{value, well}, nil
}

func orDefault(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

func (p *Plugin) disk(ctx context.Context) (answer, error) {
	path := config.From(ctx).App.StoragePath()
	if _, err := os.Stat(path); err != nil {
		path = config.From(ctx).App.BasePath
	}
	free, total, err := space(path)
	if err != nil {
		return answer{}, err
	}
	return p.room(free, total)
}

// room says how much of the disk is free.
func (p *Plugin) room(free, total uint64) (answer, error) {
	percent := 0.0
	if total > 0 {
		percent = float64(free) * 100 / float64(total)
	}
	gigabytes := math.Floor(float64(free) / (1 << 30))
	value, text := fmt.Sprintf("%.0f GB", gigabytes), fmt.Sprintf(p.say("%.0f GB free, %.0f%% of the disk.", "%.0f GB livres, %.0f%% do disco."), gigabytes, math.Floor(percent))
	if percent < leastFree {
		return answer{value: value}, problem(text)
	}
	return answer{value, text}, nil
}

func (p *Plugin) storage(ctx context.Context) (answer, error) {
	path, mark := "ptah-health-"+strings.ToLower(rand.Text())+".txt", rand.Text()
	if err := storage.Put(ctx, path, []byte(mark)); err != nil {
		return answer{}, err
	}
	read, err := storage.Get(ctx, path)
	if gone := storage.Delete(ctx, path); err == nil {
		err = gone
	}
	if err != nil {
		return answer{}, err
	}
	if string(read) != mark {
		return answer{}, problem(p.say("A file came back different.", "Um arquivo voltou diferente."))
	}
	return answer{text: p.say("A file was written, read, and deleted.", "Um arquivo foi gravado, lido e apagado.")}, nil
}

func (p *Plugin) cache(ctx context.Context) (answer, error) {
	key, mark := "ptah.health."+rand.Text(), rand.Text()
	if err := cache.Put(ctx, key, mark, time.Minute); err != nil {
		return answer{}, err
	}
	read, _, err := cache.Pull[string](ctx, key)
	if err != nil {
		return answer{}, err
	}
	if read != mark {
		return answer{}, problem(p.say("What was written did not come back.", "O que foi gravado não voltou."))
	}
	return answer{text: p.say("A value was written and read.", "Um valor foi gravado e lido.")}, nil
}

func (p *Plugin) migrations(ctx context.Context) (answer, error) {
	names, err := ptah.PendingMigrations(ctx)
	if err != nil {
		return answer{}, err
	}
	return p.pending(names)
}

func (p *Plugin) pending(names []string) (answer, error) {
	if len(names) == 0 {
		return answer{"0", p.say("All of them ran.", "Todas rodaram.")}, nil
	}
	more := ""
	if len(names) > 3 {
		more = "..."
	}
	return answer{value: strconv.Itoa(len(names))}, problem(fmt.Sprintf(p.say("%d to run: %s%s", "%d por rodar: %s%s"), len(names), strings.Join(names[:min(len(names), 3)], ", "), more))
}

func (p *Plugin) debug(ctx context.Context) (answer, error) {
	app := config.From(ctx).App
	on := p.say("On", "Ligado")
	switch {
	case !app.Debug:
		return answer{p.say("Off", "Desligado"), p.say("An error page shows no details.", "Uma página de erro não mostra detalhes.")}, nil
	case app.Env == config.Production:
		return answer{value: on}, problem(p.say("APP_DEBUG is on in production: an error page shows data and code.", "APP_DEBUG está ligado em produção: uma página de erro mostra dados e código."))
	}
	return answer{on, p.say("It is on, outside of production.", "Está ligado, fora de produção.")}, nil
}

func (p *Plugin) certificate(ctx context.Context) (answer, error) {
	at, err := url.Parse(config.From(ctx).App.URL)
	if err != nil || at.Scheme != "https" {
		return answer{"–", p.say("APP_URL does not use https.", "APP_URL não usa https.")}, nil
	}
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(at.Hostname(), orDefault(at.Port(), "443")))
	if err != nil {
		return answer{}, problem(p.say("It was not accepted, or the address did not answer.", "Não foi aceito, ou o endereço não respondeu."))
	}
	defer conn.Close()
	return p.expires(conn.(*tls.Conn).ConnectionState().PeerCertificates[0].NotAfter, time.Now())
}

func (p *Plugin) expires(end, now time.Time) (answer, error) {
	days := int(end.Sub(now) / (24 * time.Hour))
	value, text := fmt.Sprintf(p.say("%d days", "%d dias"), days), fmt.Sprintf(p.say("It expires in %d days.", "Vence em %d dias."), days)
	if days < certificateDays {
		return answer{value: value}, problem(text)
	}
	return answer{value, text}, nil
}

func (p *Plugin) webhooks(ctx context.Context) (answer, error) {
	if exists, err := schema.HasTable(ctx, webhooksTable); err != nil {
		return answer{}, err
	} else if !exists {
		return answer{"–", p.say("The plugin ptah-webhooks is not in use.", "O plugin ptah-webhooks não está em uso.")}, nil
	}
	failed, err := db.Table(webhooksTable).WhereEq("status", "failed").Where("updated_at", ">=", date.Now(ctx).UTC().Add(-24*time.Hour)).Count(ctx)
	if err != nil {
		return answer{}, err
	}
	if failed > 0 {
		return answer{value: strconv.Itoa(failed)}, problem(fmt.Sprintf(p.say("Deliveries that failed in the last 24 hours: %d.", "Entregas com falha nas últimas 24 horas: %d."), failed))
	}
	return answer{"0", p.say("No delivery failed in the last 24 hours.", "Nenhuma entrega com falha nas últimas 24 horas.")}, nil
}
