package ptah

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// uploadTypes is colsUploadAllowedTypes: png and jpg, without dots.
func (c *column) uploadTypes() []string {
	items := asList(c.raw["colsUploadAllowedTypes"])
	if text, ok := c.raw["colsUploadAllowedTypes"].(string); ok {
		items = listOf(strings.Split(text, ","))
	}
	var out []string
	for _, item := range items {
		if name := strings.ToLower(strings.TrimLeft(strings.TrimSpace(scalarText(item)), ".")); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// accept is the accept of the file input of an image.
func (c *column) accept() any {
	types := c.uploadTypes()
	switch {
	case c.kind != "image":
		return nil
	case len(types) == 0:
		return "image/*"
	}
	return "." + strings.Join(types, ",.")
}

func (c *column) isFile() bool { return c.kind == "image" || c.kind == "file" }

// disk is colsUploadDisk when the application has it, or public.
func (c *column) disk(ctx context.Context) *storage.Disk {
	name := c.text("colsUploadDisk")
	if _, ok := config.From(ctx).Filesystems.Disks[name]; !ok {
		name = "public"
	}
	return storage.Use(name)
}

func isAbsolute(path string) bool {
	return strings.HasPrefix(path, "/") || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "data:")
}

func (c *column) fileURL(ctx context.Context, path string) string {
	if path == "" || isAbsolute(path) {
		return path
	}
	link, err := c.disk(ctx).URL(ctx, path)
	if err != nil {
		return "/storage/" + path
	}
	return link
}

// uploadProblem is why a file cannot be stored, or "". The type of an image
// comes from its content, and it is never an SVG, which can carry a script.
func (p *Ptah) uploadProblem(c *column, file *web.Upload) string {
	limit := max(int64(floatAt(c.raw, "colsUploadMaxSize", 2048)), 1)
	if file.Size > limit*1024 {
		return p.t("image_error_size", "max", strconv.FormatInt(limit, 10))
	}
	kind := strings.ToLower(file.ContentType())
	if c.kind == "image" && (!strings.HasPrefix(kind, "image/") || strings.HasPrefix(kind, "image/svg")) {
		return p.t("image_error_mime")
	}
	allowed := c.uploadTypes()
	extension := strings.ToLower(strings.TrimPrefix(file.Extension(), "."))
	if extension == "" {
		extension = strings.ToLower(file.Name[strings.LastIndexByte(file.Name, '.')+1:])
	}
	same := func(name string) bool {
		return strings.Replace(name, "jpeg", "jpg", 1) == strings.Replace(extension, "jpeg", "jpg", 1)
	}
	if len(allowed) > 0 && !slices.ContainsFunc(allowed, same) {
		return p.t("image_error_type", "types", strings.Join(allowed, ", "))
	}
	return ""
}

func (c *column) uploadDirectory(table string) string {
	own := strings.Trim(strings.TrimSpace(c.text("colsUploadPath")), "/")
	if own == "" || slices.ContainsFunc(strings.Split(own, "/"), func(part string) bool { return part == "" || part == ".." }) {
		return "images/" + strings.ReplaceAll(table, "_", "-")
	}
	return own
}

// forgetFile removes a stored file; a URL is not ours to remove.
func (c *column) forgetFile(ctx context.Context, path string) {
	if path == "" || isAbsolute(path) || strings.Contains(path, "..") {
		return
	}
	if err := c.disk(ctx).Delete(ctx, path); err != nil {
		slog.WarnContext(ctx, "ptah: an old file was not deleted", "path", path, "error", err)
	}
}
