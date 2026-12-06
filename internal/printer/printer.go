// © Ben Garrett https://github.com/bengarrett/dupers

// Package printer provides printing utilities for the application.
package printer

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/gookit/color"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

// YN default value to use when there is no input given.
type YN uint

const (
	Nil YN = iota // Nil does not set a default value.
	Yes           // Yes sets the default value.
	No            // No sets the default value.
)

// Mode for the current processing count.
type Mode uint

const (
	Check Mode = iota // Check returns Checking items.
	Look              // Look returns Looking up items.
	Scan              // Scan returns Scanning files.
	Read              // Read returns Reading items.
)

const (
	Eraser      = "\u001b[2K" // Erase is an ANSI control code to erase the current line in stdout.
	CursorUp    = "\x1b[1A"   // CursorUp is an ANSI control to move the cursor up one line.
	MatchPrefix = "\n  ⤷\t"   // MatchPrefix is the prefix that's applied to dupe matches.

	cr    = "\r"
	winOS = "windows"
)

func printl(w io.Writer, a ...any) {
	_, _ = fmt.Fprintln(w, a...)
}

func printf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

// Debug prints the string to a newline whenever the value of flag is true.
func Debug(flag bool, s string) {
	if !flag {
		return
	}
	printf(os.Stdout, "∙%s\n", s)
}

// Quiet prints the string when the flag value is false.
func Quiet(flag bool, s string) {
	if flag {
		return
	}

	printf(os.Stdout, "%s\n", s)
}

// EnterKey returns the Enter keyboard code.
func EnterKey() byte {
	const lf, cr = '\u000A', '\u000D'
	if runtime.GOOS == winOS {
		return cr
	}

	return lf
}

// Stderr prints the formatted err to stderr.
func Stderr(err error) {
	if err == nil {
		return
	}

	s := strings.ToLower(err.Error())
	fmt.Fprint(os.Stderr, color.Warn.Sprintf("%s.", strings.TrimSpace(s)))
	printl(os.Stderr)
}

// StderrCR prints the formatted err to the current line of stderr.
func StderrCR(err error) {
	if err == nil {
		return
	}

	const nf = "bucket not found:"

	s := err.Error()

	switch {
	case strings.HasPrefix(s, nf):
		printl(os.Stdout, color.Info.Sprintf("%s\n",
			strings.Replace(s, nf, "New database bucket:", 1)))
		return
	case strings.HasPrefix(s, "bucket not found"):
		s = "bucket does not exist"
	}

	printl(os.Stderr, color.Warn.Sprintf("\rThe %s", s))
}

// ErrFatal prints the error and exits the program.
func ErrFatal(err error) {
	if err != nil {
		color.Error.Tips(" " + err.Error())
	}

	const fatal = 3
	os.Exit(fatal)
}

// Example is intended for help screens and prints the example command.
func Example(cmd string) {
	if cmd == "" {
		return
	}

	printl(os.Stdout, color.Debug.Sprint(cmd))
	printl(os.Stdout)
}

// EraseLine uses ANSI to erase the current line in stdout.
func EraseLine() string {
	if runtime.GOOS == winOS {
		return ""
	}

	return fmt.Sprintf("%s%s", Eraser, cr)
}

// Status prints out the current file or item processing count.
func Status(count, total int, m Mode) string {
	// to significantly improved terminal performance
	// only update the status every 1000th count
	const mod, ten = 1000, 10
	if count <= 0 || total == 0 {
		return ""
	}
	if count != total && count > mod {
		if count < mod*2 {
			// between 1000-2000, update every 100th count
			if count%(mod/ten) != 0 {
				return ""
			}
		} else if count%mod != 0 {
			// 2000+, update every 1000th count
			return ""
		}
	}

	var (
		check = "%sChecking %d of %d items "
		look  = "%sLooking up %d items     "
		scan  = "%sScanning %d files       "
		read  = "%sReading %d of %d items  "
	)

	skipping, updating := (count >= mod), (count != total)

	if skipping && updating {
		check = "%sChecking %d+ of %d items "
		look = "%sLooking up %d+ items     "
		scan = "%sScanning %d+ files       "
		read = "%sReading %d+ of %d items  "
	}

	pre, p := cr, message.NewPrinter(language.English)

	if runtime.GOOS != winOS {
		// erasing the line makes for a less flickering counter.
		// not all Windows terminals support ANSI controls.
		pre = Eraser + pre
	}

	switch m {
	case Check:
		return p.Sprintf(check, pre, number.Decimal(count), number.Decimal(total))
	case Look:
		return p.Sprintf(look, pre, number.Decimal(count))
	case Scan:
		return p.Sprintf(scan, pre, number.Decimal(count))
	case Read:
		return p.Sprintf(read, pre, number.Decimal(count), number.Decimal(total))
	}

	return ""
}

// AskYN prints the question to stdout and prompts for a yes or no reply.
// The prompt will loop unless a y or n value is given or Ctrl-C is pressed.
// alwaysYes will display the question but automatically input "y" on behalf of the user.
func AskYN(question string, alwaysYes bool, recommend YN) bool {
	const no, yes = "n", "y"

	w := os.Stdout
	prompt, suffix := recommend.Define()
	const format = "\r%s? [%s]%s: "
	ask := fmt.Sprintf(format, question, prompt, suffix)
	printf(w, "%s", ask)
	if alwaysYes {
		printl(w, yes)
		return true
	}
	for {
		// Create a new reader each iteration so leftover bytes (like Enter after
		// an invalid key) are discarded instead of triggering the default choice.
		r := bufio.NewReader(os.Stdin)
		b, err := r.ReadByte()
		if err != nil {
			ErrFatal(err)
		}

		switch strings.ToLower(string(b)) {
		case yes:
			return true
		case no:
			return false
		}

		if b == EnterKey() {
			const format = "%s%s%s\n"
			// Skip ANSI CursorUp on Windows because legacy cmd.exe consoles render it as raw characters.
			up := CursorUp
			if runtime.GOOS == winOS {
				up = ""
			}
			switch recommend {
			case Yes:
				printf(w, format, up, ask, "y")
				return true
			case No:
				printf(w, format, up, ask, "n")
				return false
			case Nil:
				continue
			}
		}
	}
}

// Define returns the prompt and suffix strings to print for a Yes or No prompt.
func (y YN) Define() (string, string) {
	var prompt string
	var suffix string
	switch y {
	case Nil:
		prompt = "Y/N"
	case Yes:
		prompt = "Y/n"
		suffix = " (default: yes) "
	case No:
		prompt = "N/y"
		suffix = " (default: no) "
	}
	return prompt, suffix
}

// Prompt prints the question to stdout and prompts for a string reply.
// The prompt will loop until Enter key or Ctrl-C are pressed.
func Prompt(question string) string {
	r := bufio.NewReader(os.Stdin)
	const format = "\r%s?: "
	printf(os.Stdout, format, question)
	for {
		s, err := r.ReadString('\n')
		if err != nil {
			ErrFatal(err)
		}

		if s != "" {
			// remove the Enter key newline from the string
			// as this character will break directory and filepaths
			return strings.TrimRight(s, "\r\n")
		}
	}
}
