package briefmodel

import (
	"fmt"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// ThinkingTokens is room on top of the answer's limit, for models that think before they answer:
// thinking counts against the same limit.
const ThinkingTokens = 12_000

const (
	// windowStep divides the context windows servers are usually given (4096, 8192, 16384, …).
	windowStep = 4096
	// maxBytesPerToken is far more than text takes (code is near 3, English near 4).
	maxBytesPerToken = 8
)

// CheckPromptRead fails with entity.ErrBriefPromptCut when the prompt tokens a server counted show
// that it read only part of the prompt. Ollama cuts a prompt longer than its window from the start
// and answers as if nothing happened, so the brief would describe a pull request the model has not
// seen. It then counts exactly its window; a window of an unusual size is caught once the prompt is
// far larger. Adapters ask only when briefs go to the operator's own server or gateway: the
// providers' own APIs refuse such a prompt. tokens is 0 when the server does not say.
func CheckPromptRead(prompt entity.BriefPrompt, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	size := int64(len(prompt.System) + len(prompt.User))
	if tokens%windowStep != 0 && size <= tokens*maxBytesPerToken {
		return nil
	}
	return fmt.Errorf("%w: it read %d tokens of a %d-byte prompt: give the model a larger context window or lower BRIEF_MAX_INPUT_BYTES", entity.ErrBriefPromptCut, tokens, size)
}
