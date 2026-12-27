package ptah

import "strings"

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
