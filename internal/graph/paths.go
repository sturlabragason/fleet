package graph

// PromptPaths are the repo paths a prompt names, as Brief reads them, for
// other spawn notes keyed on the same paths (ADR-299). Empty outside a
// git repo.
func PromptPaths(dir, prompt string) []string {
	root, err := Root(dir)
	if err != nil {
		return nil
	}
	return promptPaths(root, prompt)
}
