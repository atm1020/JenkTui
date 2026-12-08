package footer

type UpdateFooterUrlMsg struct {
	Url string
}

type FooterProcessMsg struct {
	Message string
}

type FooterCleanProcessMsg struct {
	Generation uint64
}
