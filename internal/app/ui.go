package app

//go:generate go run ./zonegen

// The values each partial in web/templates/partials takes. A page builds
// these in Go; templates never assemble a control from loose strings.

type Button struct {
	Kind          string // primary, secondary, danger, danger-outline, ghost
	Label         string
	Type          string // submit (default) or button
	ID            string
	Name, Value   string
	Disabled      bool
	Busy          bool
	Wide          bool
	Command       string
	CommandFor    string
	PopoverTarget string
	Pressed       string
	AriaLabel     string // when the label is a symbol, such as − and +
}

type LinkButton struct {
	Kind, Label, Href string
	Name              string // the accessible name, when the label alone is not enough; it starts with the label
	Wide              bool
}

type Field struct {
	ID, Name, Label, Hint string
	Type                  string // text (default), email, password, number, tel
	Value                 string
	Error                 string
	Autocomplete          string
	Inputmode             string
	MaxLength             int
	Rows                  int // a textarea's height in lines; 5 when 0
	Required              bool
	Disabled              bool
	ReadOnly              bool
	Autofocus             bool
}

// FileInput is a file sent with its form: the import's spreadsheet (R91).
type FileInput struct {
	ID, Name, Label, Hint string
	Accept                string
	Error                 string
	Required              bool
}

// Select is a drop-down of options. With Trigger set it saves when changed
// (DEC-98), posting to Trigger by htmx.
type Select struct {
	ID, Name, Label, Hint string
	Options               []Option
	Error                 string
	Trigger               string // the URL a change posts to, or ""
	Autofocus             bool
}

type Option struct {
	Value, Label string
	Selected     bool
}

type Choice struct {
	ID, Name, Type, Value string // Type is checkbox or radio
	Label, Hint           string
	Swatch                string // optional curated palette swatch class suffix
	Checked, Disabled     bool
	Error                 string
}

// Chip is a toggle. One that saves in place by htmx needs an ID, so focus
// comes back to it after the swap.
type Chip struct {
	ID, Label, Name, Value, Type string
	Pressed, Disabled            bool
	Row                          bool     // a whole row of a list, such as a name to tick (R75)
	Tags                         []string // beside the label, such as "Guest" (R46)
}

type Segment struct {
	Label, Name string
	Options     []SegmentOption
}

type SegmentOption struct {
	Label, Value      string
	Pressed, Disabled bool
}

// Pick is a joined set of links, one of them current: a choice that is a
// page of its own, such as the calendar's view, so it works as a plain GET.
type Pick struct {
	Label   string
	Options []PickOption
}

type PickOption struct {
	Label, Href string
	Current     bool
}

type Menu struct {
	ID, Label string
	Items     []MenuItem
}

type MenuItem struct{ Label, Href string }

type Dialog struct {
	Hidden              []Hidden
	ID                  string
	OpenLabel, OpenKind string
	OpenName            string // the opener's accessible name, when its label alone is not enough
	Target              string // with htmx, the element confirming swaps in place
	Title, Text         string
	CancelLabel         string
	ConfirmLabel        string
	ConfirmKind         string
	Action, CSRF        string
}

type Empty struct {
	Image, Title, Text string
	Action             *LinkButton
	Main               bool
}

type Notice struct {
	Tone        string // info, success, warning, danger
	Title, Text string
	ID          string
	Links       []LinkButton
}

type FieldError struct{ ID, Message string }

// Banner is a group's or event's made face (docs/UI-PLAN.md): a hue and a
// pattern derived from its UID, never from words a person wrote.
type Banner struct {
	Hue, Pattern int
	Small        bool
}

// Medal is one date as a calendar block: weekday, day number, month, and
// a note such as "Tonight" when it helps.
type Medal struct {
	Weekday, Num, Month, Note string
}

// People is who is coming at a glance: initial avatars and a count in
// words. Names stay in the disclosure that follows (DEC-63).
type People struct {
	Initials []Avatar
	Words    string
}

// Avatar is one person's initials on a banner-soft ground.
type Avatar struct {
	Initials string
	Hue      int
	Name     string
}

// Hidden is a value a form carries back unchanged.
type Hidden struct{ Name, Value string }

// NoticeItem is one row of the notice list.
type NoticeItem struct {
	ID               int64
	Text, Note, When string
	Read             bool
	CSRF             string
}

// errorSummary lists the fields' errors in form order.
func errorSummary(fields ...Field) []FieldError {
	var out []FieldError
	for _, f := range fields {
		if f.Error != "" {
			out = append(out, FieldError{ID: f.ID, Message: f.Error})
		}
	}
	return out
}

// focusable is a control that can show an error and take focus.
type focusable interface{ focus() (wrong bool) }

func (f *Field) focus() bool {
	if f.Error != "" {
		f.Autofocus = true
	}
	return f.Error != ""
}

func (s *Select) focus() bool {
	if s.Error != "" {
		s.Autofocus = true
	}
	return s.Error != ""
}

// focusFirstError sets autofocus on the first control with an error, in
// the order given.
func focusFirstError(controls ...focusable) {
	for _, c := range controls {
		if c.focus() {
			return
		}
	}
}
