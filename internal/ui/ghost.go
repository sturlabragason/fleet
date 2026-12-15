package ui

// Style is the overview's look (ADR-342). The zero value is classic:
// today's wall, byte for byte. Ghost turns on the operator-console look,
// and each moving part has its own switch under it. Reduced motion
// (SetStill: animation = false, NO_COLOR, FLEET_NO_ANIM) still holds every
// ghost motion at its end state. Ghost code paths check Ghost first, then
// their own switch; motion also checks m.still.
type Style struct {
	Ghost  bool // [ui] style = "ghost"
	Motion bool // [ui] motion: transitions such as the dive
	Cards  bool // [ui] title_cards: kinetic LANDED/BLOCKED/QUOTA cards
	Boot   bool // [ui] boot: the jack-in boot at start-up
}

// SetStyle switches the look. It only changes how the next frame is drawn:
// the board, cursor, queue and every other piece of state stay as they are,
// so switching back and forth is safe at any time, live.
func (m *Model) SetStyle(s Style) { m.style = s }
