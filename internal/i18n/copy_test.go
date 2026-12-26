package i18n

func flattenedStrings(value any, prefix string, out map[string]string) map[string]string {
	if out == nil {
		out = map[string]string{}
	}
	object, ok := value.(map[string]any)
	if !ok {
		if text, ok := value.(string); ok {
			out[prefix] = text
		}
		return out
	}
	for key, child := range object {
		next := key
		if prefix != "" {
			next = prefix + "." + key
		}
		flattenedStrings(child, next, out)
	}
	return out
}
