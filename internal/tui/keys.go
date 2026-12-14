package tui

// motion is a vim-style scroll or cursor movement. Every scrolling view
// reads the same keys, so they behave alike.
type motion int

const (
	noMotion motion = iota
	lineDown
	lineUp
	halfDown
	halfUp
	pageDown
	pageUp
	toTop
	toBottom
)

// motionFor maps a key to a motion. gg is two presses: the first g only
// arms pendingG, and any other key disarms it.
func (m *Model) motionFor(key string) motion {
	if key == "g" {
		if m.pendingG {
			m.pendingG = false
			return toTop
		}
		m.pendingG = true
		return noMotion
	}
	m.pendingG = false
	switch key {
	case "j", "down", "ctrl+e":
		return lineDown
	case "k", "up", "ctrl+y":
		return lineUp
	case "ctrl+d":
		return halfDown
	case "ctrl+u":
		return halfUp
	case "ctrl+f", "pgdown", " ":
		return pageDown
	case "ctrl+b", "pgup":
		return pageUp
	case "home":
		return toTop
	case "G", "end":
		return toBottom
	}
	return noMotion
}

// Start at the visible position, even if a resize shortened the page.
func (mo motion) position(at, last, page int) int {
	switch mo {
	case toTop:
		return 0
	case toBottom:
		return last
	}
	at = min(last, max(0, at))
	return min(last, max(0, at+mo.step(page)))
}

// Transcript and Context store distance from the latest entry.
func (mo motion) fromEnd(offset, last, page int) int {
	return last - mo.position(last-offset, last, page)
}

// step is how far a motion moves in a view whose window shows page
// lines or rows: positive is down. Top and bottom are the caller's.
func (mo motion) step(page int) int {
	switch mo {
	case lineDown:
		return 1
	case lineUp:
		return -1
	case halfDown:
		return max(1, page/2)
	case halfUp:
		return -max(1, page/2)
	case pageDown:
		return max(1, page-1)
	case pageUp:
		return -max(1, page-1)
	}
	return 0
}
