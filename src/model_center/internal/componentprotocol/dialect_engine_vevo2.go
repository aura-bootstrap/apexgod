package componentprotocol

func init() {
	dialectAllowedEngines["vevo2"] = true
	for _, k := range []string{"fm", "cs", "pr", "voc", "whisper", "sc_style"} {
		dialectExtraDirKeys[k] = true
	}
}
