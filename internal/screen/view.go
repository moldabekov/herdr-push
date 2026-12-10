package screen

// View is what a reader made of a screen, for showing. It carries no
// choices: what a key means is read by notify.ReadPrompt alone.
type View struct {
	// Known says the reader recognised the layout. When it is false, only
	// Rest is set, and the screen is to be shown as it is.
	Known bool
	Said  []Block // what the agent wrote last, oldest first
	Title string  // the dialog's own title, e.g. "Bash command"
	Body  string  // what the dialog is about: a command or a diff, as on screen
	Lang  string  // "bash" for a shell command, else ""
	Rest  string  // the cleaned screen without the program's own frame
}

// Block is a paragraph or a list. Lines holds the lines of a paragraph, each
// one a line the agent wrote (not a line of the terminal), or the items of
// a list.
type Block struct {
	List  bool
	Lines []string
}

// The names herdr gives the programs that have a reader.
const appClaudeCode = "claude-code"

// Read reads a screen of the program app. asks says the agent waits for an
// answer. For a program without a reader, and for a screen its reader does
// not recognise, the view is only the cleaned screen.
func Read(app, raw string, asks bool) View {
	if app == appClaudeCode {
		return readClaude(raw, asks)
	}
	return View{Rest: Clean(raw)}
}
