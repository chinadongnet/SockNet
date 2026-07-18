package tunstack

// Logger is the subset of the logging ring the TUN manager needs.
type Logger interface {
	Info(string)
	Warn(string)
	Error(string)
}
