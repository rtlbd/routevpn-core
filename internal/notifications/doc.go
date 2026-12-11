// Package notifications records in-app notifications in the same
// transaction as the event, delivers them by e-mail through the job queue,
// and queues expiry reminders. A push provider interface exists, but no
// provider is integrated yet.
//
// Design: docs/modules/notifications.md
package notifications
