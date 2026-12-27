package ptah

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.laravel.com/web"
	"golang.org/x/text/encoding/charmap"
)

var (
	textFiles  = []string{"txt", "md", "csv", "tsv", "json", "log"}
	imageFiles = []string{"png", "jpg", "jpeg", "gif", "webp", "bmp"}
)

type aiFile struct {
	name, mime string
	data       []byte
}

func extensionOf(name string) string {
	if at := strings.LastIndex(name, "."); at >= 0 {
		return strings.ToLower(name[at+1:])
	}
	return ""
}

func readAIFile(upload *web.Upload) (aiFile, error) {
	file, err := upload.Open()
	if err != nil {
		return aiFile{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	return aiFile{upload.Name, strings.ToLower(upload.ContentType()), data}, err
}

// aiExtensions are the ones a provider reads, and the ones it does not.
func (p *Ptah) aiExtensions(provider string) (allowed, blocked []string) {
	allowed, blocked = []string{}, []string{}
	documents := slices.Contains(documentProviders, providerName(provider))
	for name := range strings.SplitSeq(p.cfg.AI.AttachExtensions, ",") {
		name = strings.ToLower(strings.TrimLeft(strings.TrimSpace(name), "."))
		if name == "" || slices.Contains(allowed, name) || slices.Contains(blocked, name) {
			continue
		}
		if documents || slices.Contains(imageFiles, name) || slices.Contains(textFiles, name) {
			allowed = append(allowed, name)
		} else {
			blocked = append(blocked, name)
		}
	}
	return allowed, blocked
}

func (p *Ptah) attachmentRules(provider string) object {
	settings := p.cfg.AI
	allowed, blocked := []string{}, []string{}
	if settings.Attachments {
		allowed, blocked = p.aiExtensions(provider)
	}
	var accept []string
	for _, name := range allowed {
		accept = append(accept, "."+name)
	}
	return object{
		"enabled": settings.Attachments, "extensions": listOf(allowed), "blocked": listOf(blocked), "accept": strings.Join(accept, ","),
		"max_files": settings.AttachMaxFiles, "max_size_kb": settings.AttachMaxKB,
	}
}

// refusedFile is why a file is not accepted; empty when it is.
func (p *Ptah) refusedFile(provider string, file *web.Upload, before int) string {
	settings := p.cfg.AI
	if before >= settings.AttachMaxFiles {
		return p.t("ai_attach_too_many", "max", strconv.Itoa(settings.AttachMaxFiles))
	}
	allowed, blocked := p.aiExtensions(provider)
	extension := extensionOf(file.Name)
	switch {
	case len(allowed) > 0 && slices.Contains(blocked, extension):
		return p.t("ai_attach_provider_no_docs", "name", file.Name, "provider", provider)
	case len(allowed) > 0 && !slices.Contains(allowed, extension):
		return p.t("ai_attach_bad_type", "name", file.Name, "allowed", strings.Join(allowed, ", "))
	case (file.Size+1023)/1024 > int64(settings.AttachMaxKB):
		return p.t("ai_attach_too_big", "name", file.Name, "max", strconv.Itoa(settings.AttachMaxKB))
	}
	return ""
}

func (p *Ptah) fileText(data []byte) string {
	if !utf8.Valid(data) {
		data, _ = charmap.Windows1252.NewDecoder().Bytes(data)
	}
	if letters := []rune(string(data)); len(letters) > p.cfg.AI.AttachMaxChars {
		return string(letters[:p.cfg.AI.AttachMaxChars]) + "\n\n" + p.t("ai_attach_truncated")
	}
	return string(data)
}

// aiParts turns the files into what the provider reads. The first part says
// what came, and the last ones what did not.
func (p *Ptah) aiParts(files []aiFile, provider string) []aiPart {
	var parts, notes []aiPart
	var delivered []string
	documents := slices.Contains(documentProviders, providerName(provider))
	for _, file := range files {
		extension := extensionOf(file.name)
		switch {
		case strings.HasPrefix(file.mime, "image/") || slices.Contains(imageFiles, extension):
			mime := file.mime
			if !strings.HasPrefix(mime, "image/") {
				mime = "image/" + strings.Replace(extension, "jpg", "jpeg", 1)
			}
			parts = append(parts, aiPart{mime: mime, data: file.data, name: file.name, image: true})
			delivered = append(delivered, p.t("ai_attach_manifest_image", "name", file.name))
		case slices.Contains(textFiles, extension) || strings.HasPrefix(file.mime, "text/"):
			text := p.fileText(file.data)
			if isBlank(text) {
				notes = append(notes, aiPart{text: p.t("ai_attach_note_empty", "name", file.name)})
				continue
			}
			parts = append(parts, aiPart{text: p.t("ai_attach_inline_header", "name", file.name) + "\n\n" + text})
			delivered = append(delivered, p.t("ai_attach_manifest_text", "name", file.name))
		case documents:
			mime := file.mime
			if mime == "" || mime == "application/octet-stream" {
				mime = firstFilled(map[string]string{
					"pdf": "application/pdf", "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
				}[extension], "application/octet-stream")
			}
			parts = append(parts, aiPart{mime: mime, data: file.data, name: file.name})
			delivered = append(delivered, p.t("ai_attach_manifest_document", "name", file.name))
		default:
			notes = append(notes, aiPart{text: p.t("ai_attach_note_unsupported", "name", file.name, "provider", provider)})
		}
	}
	if delivered != nil {
		parts = append([]aiPart{{text: p.t("ai_attach_manifest", "list", strings.Join(delivered, "; "))}}, parts...)
	}
	return append(parts, notes...)
}
