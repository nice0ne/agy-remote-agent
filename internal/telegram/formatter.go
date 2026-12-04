package telegram

const MaxTelegramMessageLen = 4096

func SplitMessage(text string, limit int) []string {
	if limit <= 0 {
		limit = MaxTelegramMessageLen
	}
	if len(text) <= limit {
		return []string{text}
	}
	var chunks []string
	for len(text) > limit {
		cut := limit
		// Prefer splitting at a newline near the boundary
		for i := limit - 1; i > limit-400 && i > 0; i-- {
			if text[i] == '\n' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, text[:cut])
		text = text[cut:]
	}
	if len(text) > 0 {
		chunks = append(chunks, text)
	}
	return chunks
}
