package footer

import (
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type Status string

const (
	Running Status = "Running"
	Error
	Ready
)

const (
	notificationTTLSeconds = 5

	defaultHelpKey  = "?"
	badgeSepText    = " · "
	footerDivider   = "│"
	displayPathSep  = "  "
	slashPathSep    = " / "
	ellipsis        = "…"
	minFullHelpW    = 24
	minCompactHelpW = 12
	minToastPillW   = 4
	minRouteFloorW  = 8
	minMidWithRoute = 16
	minBadgeBudgetW = 4
)

type renderCache struct {
	valid   bool
	theme   *styles.Theme
	width   int
	user    string
	server  string
	page    string
	msg     string
	msgType util.NotiType
	helpKey string
	out     string
}

type Model struct {
	ctx   *context.ProgramContext
	wWith int

	currentPage string

	user string

	currentMsg     string
	currentMsgType util.NotiType
	notiGen        uint64

	cache renderCache
}

func NewModel(ctx *context.ProgramContext, user string) *Model {
	return &Model{
		ctx:         ctx,
		currentPage: "home",
		user:        user,
	}
}

func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) Update(msg tea.Msg) (*Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.wWith = msg.Width
	case time.Time:
		m.currentMsg = ""
	case util.FooterUrlMsg:
		m.currentPage = msg.Url
	case util.FooterNotiMsg:
		m.currentMsg = msg.Message
		m.currentMsgType = msg.Type
		m.notiGen++
		return m, m.scheduleFooterMsgClean(m.notiGen)
	case FooterCleanProcessMsg:
		if msg.Generation == 0 || msg.Generation == m.notiGen {
			m.currentMsg = ""
		}
	}
	return m, nil
}

func (m *Model) View() string {
	t := styles.GetTheme()
	rawServer := m.serverName()
	rawHelpKey := m.helpToggleKey()

	if m.cache.valid &&
		m.cache.theme == t &&
		m.cache.width == m.wWith &&
		m.cache.user == m.user &&
		m.cache.server == rawServer &&
		m.cache.page == m.currentPage &&
		m.cache.msg == m.currentMsg &&
		m.cache.msgType == m.currentMsgType &&
		m.cache.helpKey == rawHelpKey {
		return m.cache.out
	}

	out := m.render(t, rawServer, rawHelpKey)
	m.cache = renderCache{
		valid:   true,
		theme:   t,
		width:   m.wWith,
		user:    m.user,
		server:  rawServer,
		page:    m.currentPage,
		msg:     m.currentMsg,
		msgType: m.currentMsgType,
		helpKey: rawHelpKey,
		out:     out,
	}
	return out
}

func (m *Model) SetCurrentPage(page string) {
	m.currentPage = page
}

func (m *Model) scheduleFooterMsgClean(generation uint64) tea.Cmd {
	return tea.Tick(notificationTTLSeconds*time.Second, func(t time.Time) tea.Msg {
		return FooterCleanProcessMsg{Generation: generation}
	})
}

func (m *Model) serverName() string {
	if m.ctx == nil || m.ctx.ServerConfig == nil {
		return ""
	}
	return m.ctx.ServerConfig.Name
}

func (m *Model) helpToggleKey() string {
	if m.ctx != nil && m.ctx.Config != nil {
		if text := m.ctx.Config.KeyMapConfig.Global.HelpToggle.HelpText(); text != "" {
			return text
		}
	}
	return defaultHelpKey
}

func (m *Model) render(t *styles.Theme, rawServer, rawHelpKey string) string {
	fs := t.S().FooterChrome
	user := cleanSingleLine(m.user)
	server := cleanSingleLine(rawServer)
	page := cleanSingleLine(m.currentPage)
	msg := cleanSingleLine(m.currentMsg)
	helpKey := cleanSingleLine(rawHelpKey)
	if helpKey == "" {
		helpKey = defaultHelpKey
	}

	if m.wWith <= 0 {
		return renderNatural(fs, user, server, page, msg, m.currentMsgType, helpKey)
	}
	return renderFitted(fs, m.wWith, user, server, page, msg, m.currentMsgType, helpKey)
}

func renderNatural(fs styles.FooterStyles, user, server, page, msg string, msgType util.NotiType, helpKey string) string {
	var b strings.Builder

	if badge, bw := renderIdentityBadge(fs, user, server, 0); bw > 0 {
		b.WriteString(badge)
		b.WriteString(fs.Divider.Render(footerDivider))
		b.WriteString(fs.Bar.Render(" "))
	}

	if page != "" {
		route, _ := renderRoute(fs, page)
		b.WriteString(route)
		b.WriteString(fs.Bar.Render(" "))
	}

	if msg != "" {
		b.WriteString(notificationStyle(fs, msgType).Render(" " + msg + " "))
		b.WriteString(fs.Bar.Render(" "))
	} else {
		b.WriteString(fs.Divider.Render(footerDivider))
	}

	help, _ := renderHelpBadge(fs, helpKey, false)
	b.WriteString(help)
	return b.String()
}

func renderFitted(fs styles.FooterStyles, totalW int, user, server, page, msg string, msgType util.NotiType, helpKey string) string {
	helpRendered, helpW := fitHelpBadge(fs, helpKey, totalW)
	rightSepW := 0
	if helpW > 0 && totalW-helpW >= 1 {
		rightSepW = 1
	}
	rightW := helpW + rightSepW
	availBeforeHelp := totalW - rightW

	// Budget the left identity badge so route and active notifications keep room.
	var minMid int
	if msg != "" {
		minMid = min(availBeforeHelp, max(20, availBeforeHelp*3/5))
	} else {
		minMid = min(availBeforeHelp, max(16, availBeforeHelp/2))
	}
	maxLeftW := availBeforeHelp - minMid

	var leftRendered string
	leftW := 0
	if idBudget := maxLeftW - 2; idBudget >= minBadgeBudgetW {
		if badge, bw := renderIdentityBadge(fs, user, server, idBudget); bw > 0 {
			afterBadge := availBeforeHelp - bw
			switch {
			case afterBadge >= 3:
				leftRendered = badge + fs.Divider.Render(footerDivider) + fs.Bar.Render(" ")
				leftW = bw + 2
			case afterBadge >= 1:
				leftRendered = badge + fs.Divider.Render(footerDivider)
				leftW = bw + 1
			default:
				leftRendered = badge
				leftW = bw
			}
		}
	}

	midW := totalW - leftW - rightW

	var routeRendered, toastRendered string
	routeW, toastW := 0, 0

	if midW > 0 {
		if msg != "" {
			msgFullW := ansi.StringWidth(msg)
			pillFullW := msgFullW + 2
			routeFullW := ansi.StringWidth(page)

			minRouteW := 0
			if page != "" && midW >= minMidWithRoute {
				minRouteW = min(routeFullW, max(minRouteFloorW, midW/3))
			}

			maxToastW := midW
			if minRouteW > 0 {
				maxToastW = midW - minRouteW - 1
			}

			toastBudget := min(pillFullW, maxToastW)
			if toastBudget < minToastPillW {
				if midW >= minToastPillW {
					toastBudget = min(pillFullW, midW)
				} else {
					toastBudget = 0
				}
			}

			if toastBudget >= minToastPillW {
				textMax := toastBudget - 2
				toastText := msg
				if msgFullW > textMax {
					toastText = fitWidth(msg, textMax)
				}
				if tw := ansi.StringWidth(toastText); tw > 0 {
					toastRendered = notificationStyle(fs, msgType).Render(" " + toastText + " ")
					toastW = tw + 2
				}
			}

			rem := midW - toastW
			if page != "" && ((toastW > 0 && rem >= 2) || (toastW == 0 && rem >= 1)) {
				routeAvail := rem
				if toastW > 0 {
					routeAvail = rem - 1
				}
				if trimmed := truncateBreadcrumb(page, routeAvail); trimmed != "" {
					routeRendered, routeW = renderRoute(fs, trimmed)
				}
			}
		} else if page != "" {
			routeAvail := midW
			if midW >= 2 {
				routeAvail = midW - 1
			}
			if trimmed := truncateBreadcrumb(page, routeAvail); trimmed != "" {
				routeRendered, routeW = renderRoute(fs, trimmed)
			}
		}
	}

	fillW := midW - routeW - toastW

	var rightSep string
	if rightSepW == 1 {
		if toastW > 0 {
			rightSep = fs.Bar.Render(" ")
		} else {
			rightSep = fs.Divider.Render(footerDivider)
		}
	}

	var b strings.Builder
	b.WriteString(leftRendered)
	b.WriteString(routeRendered)
	if fillW > 0 {
		b.WriteString(fs.Bar.Render(strings.Repeat(" ", fillW)))
	}
	b.WriteString(toastRendered)
	b.WriteString(rightSep)
	b.WriteString(helpRendered)
	return b.String()
}

func fitHelpBadge(fs styles.FooterStyles, helpKey string, totalW int) (string, int) {
	maxW := totalW / 3
	if totalW >= minFullHelpW {
		if rendered, w := renderHelpBadge(fs, helpKey, false); w <= maxW {
			return rendered, w
		}
	}
	if totalW >= minCompactHelpW {
		if rendered, w := renderHelpBadge(fs, helpKey, true); w <= maxW {
			return rendered, w
		}
	}
	return "", 0
}

func renderHelpBadge(fs styles.FooterStyles, helpKey string, compact bool) (string, int) {
	keyW := ansi.StringWidth(helpKey)
	if compact {
		rendered := fs.Badge.Render(" ") + fs.HelpKey.Render(helpKey) + fs.Badge.Render(" ")
		return rendered, keyW + 2
	}
	rendered := fs.Badge.Render(" ") + fs.HelpKey.Render(helpKey) + fs.HelpLabel.Render(" help ")
	return rendered, keyW + len(" help ") + 1
}

// renderIdentityBadge renders the left user/server identity pill.
// When maxW <= 0, the full identity is rendered without truncation.
func renderIdentityBadge(fs styles.FooterStyles, user, server string, maxW int) (string, int) {
	if user == "" && server == "" {
		return "", 0
	}

	userIconW := ansi.StringWidth(styles.UserIcon)
	serverIconW := ansi.StringWidth(styles.ConnectedServerIcon)
	sepW := ansi.StringWidth(badgeSepText)
	pad := fs.Badge.Render(" ")

	innerMax := maxW - 2
	unlimited := maxW <= 0
	if !unlimited && innerMax <= 0 {
		return "", 0
	}

	if user != "" {
		userW := ansi.StringWidth(user)
		if server != "" {
			serverW := ansi.StringWidth(server)
			fullW := userIconW + userW + sepW + serverW
			if unlimited || fullW <= innerMax {
				rendered := pad +
					fs.BadgeIcon.Render(styles.UserIcon) +
					fs.BadgeUser.Render(user) +
					fs.BadgeSep.Render(badgeSepText) +
					fs.Badge.Render(server) +
					pad
				return rendered, fullW + 2
			}
		}

		userOnlyW := userIconW + userW
		if unlimited || userOnlyW <= innerMax {
			rendered := pad +
				fs.BadgeIcon.Render(styles.UserIcon) +
				fs.BadgeUser.Render(user) +
				pad
			return rendered, userOnlyW + 2
		}

		if innerMax >= userIconW+2 {
			u := fitWidth(user, innerMax-userIconW)
			if uw := ansi.StringWidth(u); uw > 0 {
				rendered := pad +
					fs.BadgeIcon.Render(styles.UserIcon) +
					fs.BadgeUser.Render(u) +
					pad
				return rendered, userIconW + uw + 2
			}
		}
		return "", 0
	}

	// Server-only identity when username is absent.
	serverW := ansi.StringWidth(server)
	srvOnlyW := serverIconW + serverW
	if unlimited || srvOnlyW <= innerMax {
		rendered := pad +
			fs.BadgeIcon.Render(styles.ConnectedServerIcon) +
			fs.BadgeUser.Render(server) +
			pad
		return rendered, srvOnlyW + 2
	}
	if innerMax >= serverIconW+2 {
		s := fitWidth(server, innerMax-serverIconW)
		if sw := ansi.StringWidth(s); sw > 0 {
			rendered := pad +
				fs.BadgeIcon.Render(styles.ConnectedServerIcon) +
				fs.BadgeUser.Render(s) +
				pad
			return rendered, serverIconW + sw + 2
		}
	}
	return "", 0
}

func renderRoute(fs styles.FooterStyles, route string) (string, int) {
	if route == "" {
		return "", 0
	}
	sep := detectPathSeparator(route)
	if sep == "" {
		return fs.RouteLeaf.Render(route), ansi.StringWidth(route)
	}

	parts := strings.Split(route, sep)
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteString(fs.RouteSep.Render(sep))
		}
		if i == len(parts)-1 {
			b.WriteString(fs.RouteLeaf.Render(part))
		} else {
			b.WriteString(fs.RouteParent.Render(part))
		}
	}
	return b.String(), ansi.StringWidth(route)
}

// truncateBreadcrumb fits route into maxW cells. For multi-segment breadcrumbs
// it preserves trailing (leaf) segments with a leading ellipsis so the active
// job/build/console remains visible on narrow terminals.
func truncateBreadcrumb(route string, maxW int) string {
	if maxW <= 0 || route == "" {
		return ""
	}
	if ansi.StringWidth(route) <= maxW {
		return route
	}

	if sep := detectPathSeparator(route); sep != "" {
		parts := strings.Split(route, sep)
		last := parts[len(parts)-1]
		if last != "" {
			prefix := ellipsis + sep
			candidate := last
			if ansi.StringWidth(prefix+candidate) <= maxW {
				for i := len(parts) - 2; i >= 0; i-- {
					next := parts[i] + sep + candidate
					if ansi.StringWidth(prefix+next) > maxW {
						break
					}
					candidate = next
				}
				return prefix + candidate
			}
			if ansi.StringWidth(ellipsis+last) <= maxW {
				return ellipsis + last
			}
			return fitWidth(last, maxW)
		}
	}
	return fitWidth(route, maxW)
}

func fitWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	out := ansi.Truncate(s, maxW, ellipsis)
	if ansi.StringWidth(out) > maxW {
		out = ansi.Truncate(s, maxW, "")
	}
	return out
}

func detectPathSeparator(route string) string {
	if strings.Contains(route, displayPathSep) {
		return displayPathSep
	}
	if strings.Contains(route, slashPathSep) {
		return slashPathSep
	}
	return ""
}

func notificationStyle(fs styles.FooterStyles, typ util.NotiType) lipgloss.Style {
	switch typ {
	case util.NotiWarning:
		return fs.NotiWarning
	case util.NotiError:
		return fs.NotiError
	case util.NotiSuccess:
		return fs.NotiSuccess
	case util.NotiSkipped:
		return fs.NotiSkipped
	default:
		return fs.NotiInfo
	}
}

func cleanSingleLine(s string) string {
	if s == "" {
		return ""
	}
	needsClean := false
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f || c >= 0x80 {
			needsClean = true
			break
		}
	}
	if !needsClean {
		return strings.TrimSpace(s)
	}
	replaced := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(util.SanitizeDisplayText(replaced))
}
