package notifications

// SetReminderPage changes the reminder page size for a test.
func SetReminderPage(n int) (restore func()) {
	old := reminderPage
	reminderPage = n
	return func() { reminderPage = old }
}
