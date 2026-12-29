package ptah

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// A listing longer than exportConfig.asyncThreshold is exported by a worker.
// The rows are the ones of the moment the person asked: the request resolves
// their ids, and the job only writes the file. The exports panel lists the
// files of a person until they expire.

const (
	exportsPerPage = 10
	// exportsPoll is how often the panel refreshes while a file is not ready.
	exportsPoll = 5000
)

// queueAllows reads asyncExport: with enabled, excel is on unless it is false,
// and pdf only when it is true.
func (cfg *screenConfig) queueAllows(format string) bool {
	async := asMap(at(cfg.raw, "exportConfig", "asyncExport"))
	if phpEmpty(async["enabled"]) {
		return false
	}
	if format == "pdf" {
		return !phpEmpty(async["pdf"])
	}
	return !isBoolFalse(async["excel"])
}

// queueExport hands the whole listing to a worker when it is too long to wait
// for.
func (e *engine) queueExport(r *web.Request, format string) (queued bool, err error) {
	threshold := int64(floatOf(at(e.cfg.raw, "exportConfig", "asyncThreshold")))
	user, known := userKey(e.user)
	if threshold <= 0 || !known || !e.cfg.queueAllows(format) || !hasWorker(r) {
		return false, nil
	}
	q, err := e.orderedListing(r)
	if err != nil {
		return false, err
	}
	if total, err := q.count(r); err != nil || total <= threshold {
		return false, err
	}
	ids, _, err := e.listingIDs(r, e.app.cfg.ExportMaxRows)
	if err != nil {
		return false, err
	}
	payload := object{
		"version": int64(1), "userId": user, "guard": nil, "screen": e.screen.key, "ids": ids, "columns": fieldsOf(e.exportColumns()),
		"order": e.sort, "direction": e.direction, "format": format, "orientation": at(e.cfg.raw, "exportConfig", "orientation"), "trashed": e.trashed,
	}
	var company any
	if e.company != 0 {
		company = e.company
	}
	row, err := firstRecord(r, frag(`insert into ptah_exports (user_id, company_id, model, route, format, status, payload, created_at, updated_at)
		values (?, ?::bigint, ?, left(?, 255), ?, 'queued', ?::json, current_timestamp, current_timestamp) returning id`,
		user, company, e.screen.key, strings.TrimPrefix(r.URL.Path, "/"), format, string(encodeJSON(payload))))
	if err != nil {
		return false, failed("queueing an export", err)
	}
	id, _ := intOf(row["id"])
	_, err = queue.Dispatch(r, generateExport{ExportID: id})
	return err == nil, err
}

// hasWorker reports a queue that runs jobs later. sync would hold the request,
// and discard would never write the file.
func hasWorker(ctx context.Context) bool {
	settings := config.From(ctx).Queue
	driver := settings.Connections[settings.Default].Driver
	return driver != "sync" && driver != "discard" && settings.Default != "sync" && settings.Default != "discard"
}

type generateExport struct {
	ExportID int64 `json:"export_id"`
}

func (generateExport) JobName() string { return "ptah.export" }

func (generateExport) JobOptions() queue.Options {
	return queue.Options{Tries: 2, Backoff: []time.Duration{30 * time.Second}, Timeout: 10 * time.Minute}
}

func (j generateExport) Handle(ctx context.Context) error {
	return servicesOf(ctx).generate(ctx, j.ExportID)
}

func (j generateExport) Failed(ctx context.Context, err error) error {
	slog.ErrorContext(ctx, "ptah: a queued export failed", "export", j.ExportID, "error", err)
	message := err.Error()
	// The text of a database error has SQL and values in it.
	if _, ok := errors.AsType[*db.QueryError](err); ok && !config.From(ctx).App.Debug {
		message = servicesOf(ctx).t("export_error_generic")
	}
	return failExport(ctx, j.ExportID, message)
}

func failExport(ctx context.Context, id int64, message string) error {
	_, err := execute(ctx, frag("update ptah_exports set status = 'failed', error = ?, updated_at = current_timestamp where id = ?", message, id))
	return err
}

func (p *Ptah) generate(ctx context.Context, id int64) error {
	row, err := firstRecord(ctx, frag("select payload, company_id from ptah_exports where id = ? and (expires_at is null or expires_at >= current_timestamp)", id))
	if row == nil || err != nil {
		return err
	}
	payload := asMap(jsonOf(row["payload"]))
	key := textAt(payload, "screen")
	format := "excel"
	if payload["format"] == "pdf" {
		format = "pdf"
	}
	e, err := p.openForOwner(ctx, key, textAt(payload, "userId"), intValue(row["company_id"]))
	if err != nil {
		return err
	}
	if e == nil {
		return failExport(ctx, id, p.t("export_failed_screen", "screen", key))
	}
	if !e.exportEnabled() || !e.cfg.queueAllows(format) {
		return failExport(ctx, id, p.t("export_failed_disabled", "screen", key))
	}
	e.trashed = payload["trashed"] == true && e.cfg.allows("restore")
	if _, err := execute(ctx, frag("update ptah_exports set status = 'processing', updated_at = current_timestamp where id = ?", id)); err != nil {
		return err
	}
	file, err := e.exportFile(ctx, payload)
	if err != nil {
		return err
	}
	if file == nil {
		return failExport(ctx, id, p.t("export_failed_no_columns"))
	}
	name := fileSlug(key) + "-" + strconv.FormatInt(id, 10) + "-" + date.Now(ctx).UTC().Format("2006-01-02-150405") + "-" + randomToken(4) + "." + file.extension
	name = strings.TrimPrefix(path.Join(strings.Trim(p.cfg.ExportPath, "/"), name), "/")
	if err := storage.Use(p.cfg.ExportDisk).Put(ctx, name, file.content); err != nil {
		return failed("storing an export", err)
	}
	_, err = execute(ctx, frag(`update ptah_exports set status = 'done', file_disk = ?, file_path = ?, rows = ?,
		expires_at = current_timestamp + ? * interval '1 second', updated_at = current_timestamp where id = ?`,
		p.cfg.ExportDisk, name, file.rows, int64(p.cfg.ExportTTL/time.Second), id))
	return err
}

// exportsPage is what the panel shows. It never has the payload, the path of a
// file, or its owner.
func (p *Ptah) exportsPage(r *web.Request, user int64) (object, error) {
	page, _ := intOf(int64(phpFloat(textAt(requestQuery(r), "page"))))
	counted, err := firstRecord(r, frag("select count(*) as total, count(*) filter (where status in ('queued', 'processing')) as pending from ptah_exports where user_id = ?", user))
	if err != nil {
		return nil, err
	}
	total, _ := intOf(counted["total"])
	pending, _ := intOf(counted["pending"])
	last := max(1, (total+exportsPerPage-1)/exportsPerPage)
	page = min(max(page, 1), last)
	rows, err := selectRecords(r, frag(`select id, model, format, status, error, rows, created_at, coalesce(expires_at < current_timestamp, false) as expired
		from ptah_exports where user_id = ? order by created_at desc, id desc limit ? offset ?`, user, exportsPerPage, (page-1)*exportsPerPage))
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	data := []any{}
	for _, row := range rows {
		key := scalarText(row["model"])
		if _, known := titles[key]; !known {
			titles[key] = key
			if s := p.screens.find(key); s != nil {
				cfg, err := loadConfig(r, p.screens, s)
				if err != nil {
					return nil, err
				}
				if cfg != nil {
					titles[key] = cfg.title
				}
			}
		}
		item := object{
			"id": row["id"], "model": titles[key], "format": row["format"], "status": row["status"], "error": nil, "rows": row["rows"],
			"created_at": nil, "created_at_display": nil, "expired": ptahBool(row["expired"]), "download_url": nil,
		}
		if message := scalarText(row["error"]); row["status"] == "failed" && message != "" {
			item["error"] = message
		}
		if at, ok := parseDateTime(scalarText(row["created_at"])); ok {
			item["created_at"], item["created_at_display"] = at.Format("2006-01-02T15:04:05")+"+00:00", dateFormat(at, "d/m/Y H:i:s")
		}
		if row["status"] == "done" && !ptahBool(row["expired"]) {
			item["download_url"] = "/ptah/export/file/" + scalarText(row["id"])
		}
		data = append(data, item)
	}
	out := object{
		"data": data, "meta": object{"current_page": page, "last_page": last, "per_page": int64(exportsPerPage), "total": total},
		"has_pending": pending > 0, "poll_ms": nil,
	}
	if pending > 0 {
		out["poll_ms"] = int64(exportsPoll)
	}
	return out, nil
}

func (p *Ptah) showExports(r *web.Request) *web.Response {
	// No row belongs to user zero, so a guest gets an empty page.
	user, _ := userKey(auth.ID(r))
	page, err := p.exportsPage(r, user)
	if err != nil {
		return web.Fail(err)
	}
	return respond(page)
}

func (p *Ptah) removeExport(r *web.Request) *web.Response {
	user, known := userKey(auth.ID(r))
	id, err := strconv.ParseInt(r.PathValue("export"), 10, 64)
	if err != nil || !known {
		return web.Fail(notFound())
	}
	row, err := firstRecord(r, frag("select id, file_disk, file_path from ptah_exports where id = ? and user_id = ?", id, user))
	if err == nil && row == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	if _, err := forgetExport(r, row); err != nil {
		return web.Fail(err)
	}
	page, err := p.exportsPage(r, user)
	if err != nil {
		return web.Fail(err)
	}
	page["ok"] = true
	return respond(page)
}

// forgetExport removes the row and its file.
func forgetExport(ctx context.Context, row Record) (removed bool, err error) {
	disk, name := scalarText(row["file_disk"]), scalarText(row["file_path"])
	if _, known := config.From(ctx).Filesystems.Disks[disk]; known && name != "" {
		if err := storage.Use(disk).Delete(ctx, name); err != nil {
			slog.WarnContext(ctx, "ptah: could not remove an exported file", "path", name, "error", err)
		} else {
			removed = true
		}
	}
	_, err = execute(ctx, frag("delete from ptah_exports where id = ?", row["id"]))
	return removed, err
}

func (p *Ptah) downloadQueuedExport(r *web.Request) *web.Response {
	id, err := strconv.ParseInt(r.PathValue("export"), 10, 64)
	if err != nil {
		return web.Fail(notFound())
	}
	row, err := firstRecord(r, frag("select user_id, model, status, file_disk, file_path, coalesce(expires_at < current_timestamp, false) as expired from ptah_exports where id = ?", id))
	if err == nil && row == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	if scalarText(row["user_id"]) != auth.ID(r) {
		return web.Fail(p.forbidden())
	}
	// The person may have lost the permission since.
	e, err := p.openScreen(r, scalarText(row["model"]), false)
	if err != nil {
		return web.Fail(err)
	}
	disk, name := scalarText(row["file_disk"]), scalarText(row["file_path"])
	_, known := config.From(r).Filesystems.Disks[disk]
	switch {
	case !e.exportEnabled():
		err = p.forbidden()
	case row["status"] != "done":
		err = notFound()
	case ptahBool(row["expired"]):
		err = web.Errorf(http.StatusGone, "Gone")
	case !known || name == "":
		err = notFound()
	default:
		var found bool
		if found, err = storage.Use(disk).Exists(r, name); err == nil && !found {
			err = notFound()
		}
	}
	if err != nil {
		return web.Fail(err)
	}
	return web.DiskDownload(storage.Use(disk), name, path.Base(name))
}

type pruneExports struct{}

func (*pruneExports) Name() string { return "ptah:export-prune" }
func (*pruneExports) Description() string {
	return "Delete the queued exports that expired or never finished"
}

func (*pruneExports) Run(ctx context.Context, c *console.Console) error {
	ttl := int64(servicesOf(ctx).cfg.ExportTTL / time.Second)
	rows, err := selectRecords(ctx, frag(`select id, file_disk, file_path from ptah_exports where expires_at < current_timestamp
		or status in ('queued', 'processing', 'failed') and created_at < current_timestamp - ? * interval '1 second'`, ttl))
	if err != nil {
		return err
	}
	files := 0
	for _, row := range rows {
		removed, err := forgetExport(ctx, row)
		if err != nil {
			return err
		}
		if removed {
			files++
		}
	}
	c.Successf("Deleted %d exports and %d files.", len(rows), files)
	return nil
}
