package ptah

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// Files attached to a record go to a private disk under a random name. There
// is never a public URL: a download finds the record through the screen, and
// the file under that record.

const (
	attachmentsPerUpload = 10
	attachmentsShown     = 200
	attachmentsCounted   = 200
	defaultAttachments   = "pdf,jpg,jpeg,png,webp,txt,csv,xlsx,xls,doc,docx,zip"
)

func (e *engine) attachmentsEnabled() bool {
	return !isBoolFalse(at(e.cfg.raw, "attachments", "enabled")) && e.app.screens.hasAttachments(e.cfg.table) && e.ability(e.cfg.permissionGate("attachments"))
}

func (e *engine) attachmentsWritable() bool { return e.perms.update && e.attachmentsEnabled() }

// attached matches the files of a record that were not removed.
func (e *engine) attached(id string) fragment {
	return frag("subject_type = ? and subject_id = ? and deleted_at is null", e.cfg.table, id)
}

func (e *engine) attachmentList(ctx context.Context, id string) (object, error) {
	where := e.attached(id)
	rows, err := selectRecords(ctx, frag("select id, original_name, size, mime, created_at, count(*) over () as total from ptah_attachments where "+where.sql+
		" order by id desc limit "+strconv.Itoa(attachmentsShown), where.args...))
	if err != nil {
		return nil, err
	}
	data, total := []any{}, any(int64(0))
	for _, row := range rows {
		total = row["total"]
		data = append(data, object{
			"id": row["id"], "name": scalarText(row["original_name"]), "size": attachmentSize(floatOf(row["size"])), "when": momentText(row["created_at"]), "mime": row["mime"],
			"url": "/ptah/api/crud/" + url.PathEscape(e.screen.key) + "/" + id + "/attachments/" + scalarText(row["id"]) + "/download",
		})
	}
	return object{"data": data, "count": total}, nil
}

func attachmentSize(bytes float64) string {
	if bytes >= 1<<20 {
		return floatText(math.Round(bytes/(1<<20)*10)/10) + " MB"
	}
	return floatText(max(math.Round(bytes/1024), 1)) + " KB"
}

func (p *Ptah) showAttachments(r *web.Request) *web.Response {
	e, _, err := p.openRecord(r, (*engine).attachmentsEnabled)
	if err != nil {
		return web.Fail(err)
	}
	list, err := e.attachmentList(r, r.PathValue("id"))
	if err != nil {
		return web.Fail(err)
	}
	return respond(list)
}

// realExtension is the type of a file by its content. Text has no signature,
// so its name decides.
func realExtension(file *web.Upload) string {
	extension := strings.TrimPrefix(file.Extension(), ".")
	kind, _, _ := strings.Cut(file.ContentType(), ";")
	if extension == "" || slices.Contains([]string{"text/plain", "text/csv", "text/tab-separated-values", "application/json"}, kind) {
		extension = file.Name[strings.LastIndexByte(file.Name, '.')+1:]
	}
	return strings.ToLower(extension)
}

func sameExtension(a, b string) bool {
	jpeg := func(name string) string { return strings.Replace(name, "jpeg", "jpg", 1) }
	return jpeg(a) == jpeg(b)
}

func (p *Ptah) attachmentTypes() []string {
	var out []string
	for name := range strings.SplitSeq(p.cfg.AttachmentTypes, ",") {
		if name = strings.ToLower(strings.TrimLeft(strings.TrimSpace(name), ".")); name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return strings.Split(defaultAttachments, ",")
	}
	return out
}

// attachmentProblems are the errors of an upload, by the key of the request.
func (p *Ptah) attachmentProblems(files []*web.Upload) ordered {
	var out ordered
	files = slices.DeleteFunc(files, func(file *web.Upload) bool { return file == nil })
	attribute := p.t("attr_files")
	if len(files) == 0 {
		out.set("files", []any{p.t("v_required", "attribute", attribute)})
	} else if len(files) > attachmentsPerUpload {
		out.set("files", []any{p.t("v_max_items", "attribute", attribute, "n", strconv.Itoa(attachmentsPerUpload))})
	}
	if len(out.keys) > 0 {
		return out
	}
	types := p.attachmentTypes()
	for i, file := range files {
		var messages []any
		if file.Size > p.cfg.AttachmentMaxKB*1024 {
			messages = append(messages, p.t("v_max_kb", "attribute", file.Name, "n", strconv.FormatInt(p.cfg.AttachmentMaxKB, 10)))
		}
		extension := realExtension(file)
		if !slices.ContainsFunc(types, func(name string) bool { return sameExtension(name, extension) }) {
			messages = append(messages, p.t("v_mimes", "attribute", file.Name, "values", strings.Join(types, ", ")))
		}
		if messages != nil {
			out.set("files."+strconv.Itoa(i), messages)
		}
	}
	return out
}

func (p *Ptah) attachFiles(r *web.Request) *web.Response {
	e, _, err := p.openRecord(r, (*engine).attachmentsWritable)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Bind[struct {
		Files []*web.Upload `json:"files"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if problems := p.attachmentProblems(form.Files); len(problems.keys) > 0 {
		return unprocessable(object{"message": asList(problems.values[problems.keys[0]])[0], "errors": problems})
	}
	id := r.PathValue("id")
	var user, guard, company any
	if key, ok := userKey(e.user); ok {
		user, guard = key, "web"
	}
	if e.company > 0 {
		company = e.company
	}
	for _, file := range form.Files {
		path, err := file.Store(r, storage.Use(p.cfg.AttachmentDisk), "ptah-attachments/"+e.cfg.table+"/"+id)
		if err != nil {
			return web.Fail(failed("storing an attachment", err))
		}
		_, err = execute(r, frag(`insert into ptah_attachments
			(subject_type, subject_id, disk, path, original_name, mime, size, user_id, user_guard, company_id, created_at, updated_at)
			values (?, ?, ?, ?, left(?, 255), left(?, 150), ?, ?::bigint, ?::text, ?::bigint, current_timestamp, current_timestamp)`,
			e.cfg.table, id, p.cfg.AttachmentDisk, path, file.Name, file.ContentType(), file.Size, user, guard, company))
		if err != nil {
			return web.Fail(failed("storing an attachment", err))
		}
	}
	return e.respondAttachments(r, http.StatusCreated, object{"text": p.t("attachments_uploaded"), "level": "success"})
}

func (e *engine) respondAttachments(r *web.Request, status int, messages ...any) *web.Response {
	list, err := e.attachmentList(r, r.PathValue("id"))
	if err != nil {
		return web.Fail(err)
	}
	list["ok"], list["messages"] = true, append([]any{}, messages...)
	return respond(list).WithStatus(status)
}

// attachment is a file of the record in the path; nil when it is not one.
func (e *engine) attachment(r *web.Request) (Record, error) {
	id, err := strconv.ParseInt(r.PathValue("attachment"), 10, 64)
	if err != nil {
		return nil, nil
	}
	where := e.attached(r.PathValue("id"))
	return firstRecord(r, frag("select id, disk, path, original_name from ptah_attachments where "+where.sql+" and id = ?", append(where.args, id)...))
}

func (p *Ptah) downloadAttachment(r *web.Request) *web.Response {
	e, _, err := p.openRecord(r, (*engine).attachmentsEnabled)
	if err != nil {
		return web.Fail(err)
	}
	row, err := e.attachment(r)
	if err != nil {
		return web.Fail(err)
	}
	disk, path := scalarText(row["disk"]), scalarText(row["path"])
	found := path != ""
	if _, known := config.From(r).Filesystems.Disks[disk]; found && known {
		found, err = storage.Use(disk).Exists(r, path)
	} else {
		found = false
	}
	if err != nil || !found {
		return web.Fail(web.Errorf(http.StatusNotFound, "%s", p.t("attachments_missing")))
	}
	return web.DiskDownload(storage.Use(disk), path, firstFilled(scalarText(row["original_name"]), "download"))
}

// removeAttachment hides a file. The row and the file stay, so a mistake can
// be undone in the database.
func (p *Ptah) removeAttachment(r *web.Request) *web.Response {
	e, _, err := p.openRecord(r, (*engine).attachmentsWritable)
	if err != nil {
		return web.Fail(err)
	}
	row, err := e.attachment(r)
	if err == nil && row == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	if _, err := execute(r, frag("update ptah_attachments set deleted_at = current_timestamp, updated_at = current_timestamp where id = ?", row["id"])); err != nil {
		return web.Fail(err)
	}
	return e.respondAttachments(r, http.StatusOK)
}

// countAttachments counts the files of the records of a page. A record the
// screen does not reach counts zero.
func (p *Ptah) countAttachments(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if !e.attachmentsEnabled() {
		return web.Fail(p.forbidden())
	}
	counts := ordered{values: object{}}
	var ids []string
	given := requestQuery(r)["ids"]
	items := asList(given)
	for _, key := range storedKeys(asMap(given)) {
		items = append(items, asMap(given)[key])
	}
	for _, item := range items {
		if id := scalarText(item); isRowID(id) && !slices.Contains(ids, id) && len(ids) < attachmentsCounted {
			ids = append(ids, id)
			counts.set(id, int64(0))
		}
	}
	if len(ids) > 0 {
		where := e.reachIDs(ids)
		if e.cfg.softDeletes() {
			where = allOf(where, frag(e.name("deleted_at")+" is null"))
		}
		rows, err := selectRecords(r, frag("select subject_id, count(*) as n from ptah_attachments where subject_type = ? and deleted_at is null and subject_id in (select "+
			e.name("id")+"::text from "+quote(e.cfg.table)+" where "+where.sql+") group by subject_id", append([]any{e.cfg.table}, where.args...)...))
		if err != nil {
			return web.Fail(err)
		}
		for _, row := range rows {
			counts.set(scalarText(row["subject_id"]), row["n"])
		}
	}
	return respond(object{"counts": counts})
}
