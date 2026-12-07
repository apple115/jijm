package app

func sshResourceButton(text, label string, action func()) {
	actionButton(actionNeutral, text, label, "", false, action)
}
