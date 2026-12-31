# D08-mails

The emails, the words of the event on the owner's calendar, and the entry a visitor can add to a calendar of their own. Each email is a pair of templates under `assets/`, one HTML and one plain text, with its subject beside the text. `internal/mails` says who gets it, gives it its data and writes the message; `internal/entry` writes the links and the file of the visitor's entry. The templates' comments say what each takes. When an email goes out, is tried again or is dropped is `D07-calls`.

Every email comes from the account the scheduler acts for, under the owner's name. One to a visitor is addressed to them by name, and a reply goes to the owner alone. While the account and the owner's address are the same, a reply would go there without `Reply-To` too; it is written all the same, so that replies reach the owner whichever account a setting names. What a visitor types is free text, so it is written so that it reads as typed and can add neither a header nor a recipient, nor markup to the HTML.

An email is written at the moment it is sent, from the booking as it is then. So a confirmation that went out late says how long is really left, the email with a new time tells the latest one when the owner has moved the call again meanwhile, and an email still waiting when a release changes has the words and links of the release that sends it. The confirmation leaves out the day and the time, because nothing is scheduled until the visitor confirms.

An address that asks for another time while it has a call is sent the scheduled email again, the same in everything but its date. When the owner has moved a call on the calendar, the visitor gets the email with the new time. It holds what the scheduled email does, the links to add the call among it, under words of its own. The email 15 minutes before the call leads to the call and, like the reminder, can cancel it. Times are in the zone the visitor booked in, and in the owner's emails in the owner's.

Every link to a page leads to the owner's own site, at the address `SCHEDULER_SITE_URL` gives whatever the services file says, with the booking's secret after the `#`, which a browser sends to no server. The Meet link and the Google and Outlook links are the only others.

The Meet link a visitor is given is the call's own when it has one and the owner's standing link when it has none. Every call gets its own when it is confirmed; only one scheduled by a release that made none lacks it. That call is not given one afterwards, which would put two links in the visitor's hands.

## The owner's event

The title and the description are two templates of one text file, `event.txt`. The owner is the only reader, so they hold the visitor's details and note, and no cancel link. Nor do they hold a Meet link: the event's own Join button is the one place the owner finds it, so no text can show him another link than the visitor has. Google reads a description as HTML and a title as plain text, so only the description is escaped.

## The visitor's own calendar

The scheduled email and the one with a new time offer three ways to add the call, and a visitor who presses none has nothing on their calendar. All three carry the words of `entry.txt` and the hour in UTC, which each calendar shows in its own zone. Neither email has an attachment, because a mail program can turn one into a question to accept.

- **Google**: the `calendar.google.com` template link, which opens a filled-in event for the visitor to save. Fetched signed out on 2026-12-27, it went to Google's sign-in with the title, times, details and place kept for after it.
- **Outlook**: the compose link on `outlook.office.com`.
- **Apple**: a page of the owner's site that sends the browser on to the calendar file, or says how the call stands when there is none to give (`D14-visitor-calls`). Any other calendar program takes the file too.

Nothing here reaches an entry a visitor has already added. After a move it stays at the old time until the visitor changes it, and the links of the email with the new time give the new one.

A space in the Google and Outlook links is `%20`, since not every calendar reads a `+` as one.

## Recorded decisions

- **The email 15 minutes before a call goes to the visitor alone.** The owner asked for the visitor's only (2026-12-30).
- **Outlook's link is the one of `outlook.office.com`, not `outlook.live.com`.** Microsoft documents neither. Opened signed out on 2026-12-27, the first went on to `outlook.cloud.microsoft` with every parameter kept and asked for a sign-in at the authority that takes work and personal accounts alike; the second asks at the one for personal accounts only, which turns every work account away. A personal account may land on its calendar without the entry filled in, as one user reported on Microsoft's forum in 2025; the file serves them.
- **The file has no `METHOD`, no organizer and no attendee.** RFC 5546 makes a method an exchange between an organizer and attendees, and `PUBLISH` requires an organizer. Without them a calendar has nothing to ask an answer to.
- **The entry's `UID` is the booking's id**, so adding the file twice leaves one entry.

## REQUIREMENTS

- R-QKQA-G556: The `internal/mails` package MUST export `func Wanted(kind string, b store.Booking, now time.Time) bool`, `func Build(s settings.Settings, kind string, b store.Booking, now time.Time) ([]byte, error)`, `func Event(b store.Booking) (title, description string)` and `func Entry(s settings.Settings, b store.Booking) entry.Entry`, `entry` being `internal/entry`.
- R-DI2E-0IU6: The `internal/entry` package MUST export `type Entry struct { UID, Title, Location, Description string; Start, End time.Time }`, with exactly these fields in this order, `func Google(e Entry) string`, `func Outlook(e Entry) string` and `func File(e Entry, now time.Time) []byte`.
- R-VFPP-CUYN: Every email MUST be one `multipart/alternative` message of a plain-text part and then an HTML part, with no attachment, the two parts and the subject being what the templates `email-<kind>` of the `.txt` and of the `.html` files of `assets/` and `email-<kind>-subject` of the `.txt` files give, line ends aside, for the one set of data this document states for the kind, a `store.MailAlready` taking the templates and the data of a `store.MailScheduled`.
- R-X4TB-LRFK: Every email MUST be from the address `Settings.GoogleAccount` under the name `Settings.OwnerName`, with `Settings.OwnerEmail` alone as its `Reply-To`, also when the two addresses differ.
- R-RHHC-KUNS: An email of the kind `store.MailOwnerScheduled` or `store.MailOwnerCancelled` MUST be addressed to `Settings.OwnerEmail` alone, and one of any other kind to the booking's `Email` alone, under the booking's `Name`.
- R-AIF0-9QBY: Whatever a booking's `Name`, `Email`, `Phone` and `Note` hold, each MUST read in an email as the booking has it, a line break or control character in a header being a space, and add no header field, no recipient and no markup to it.
- R-68N1-STJ2: The `store.MailAlready` email about a booking MUST be the same as the `store.MailScheduled` email about it in everything but its `Date`.
- R-69UY-6L9R: The Meet link of a call, the only one its visitor's emails and calendar entry give, MUST be the booking's `MeetURL` when that is not empty and `Settings.MeetURL` otherwise.
- R-X794-DAWY: The data of a `store.MailConfirm` email MUST be exactly `.Owner`, what `Settings.Owner()` returns, `.ConfirmURL`, the `urls.SiteConfirm` of the booking's `Link`, and `.Left`, the `when.LeftUntil` of the booking's `HoldEnds` at the time of sending, the day and the time of the call not among them.
- R-RIP8-YMEH: The data of a `store.MailScheduled`, `store.MailMoved`, `store.MailReminder` or `store.MailStarting` email MUST have `.Owner`, what `Settings.Owner()` returns, `.When`, the `when.At` of the call's start in the booking's `Zone`, `.MeetURL` and `.MeetText`, the call's Meet link with and without its leading `https://`, and `.ManageURL`, the `urls.SiteCancel` of the booking's `Link`, and that of a `store.MailScheduled` or `store.MailMoved` also `.GoogleURL` and `.OutlookURL`, the `entry.Google` and `entry.Outlook` of the booking's `Entry`, and `.AppleURL`, the `urls.SiteEntry` of its `Link`.
- R-QN63-7OMK: The data of a `store.MailCancelled` email MUST have `.Owner`, what `Settings.Owner()` returns, `.When`, the `when.At` of the call's start in the booking's `Zone`, and `.CalendarURL`, the `urls.SiteCalendar` in the booking's `Zone`.
- R-RJX5-CE56: The data of every email to the owner MUST have `.When`, the `when.At` of the call's start in the owner's zone, `.Name`, `.Email`, `.Phone` and `.Note`, the booking's, and `.PhoneDial`, the `settings.Dial` of its `Phone`.
- R-VJDE-I66Q: The event a confirmation puts on the owner's calendar MUST have the title and the description `Event` returns: what the templates `event-title` and `event` of the `.txt` files of `assets/` give for the booking's `Name`, `Email`, `Phone` and `Note` alone, and so neither a Meet link nor a cancel link, the description showing each of them escaped for HTML.
- R-XEKI-NXD4: `Entry` MUST return an entry with the booking's `ID` as its `UID`, the call's start and an hour later as `Start` and `End`, and as `Title`, `Location` and `Description` what the templates `entry-title`, `entry-location` and `entry` of the `.txt` files of `assets/` give, executed with data having `.Owner`, what `Settings.Owner()` returns, and `.MeetURL`, the call's Meet link.
- R-DGUH-MR3H: `entry.Google(e)` MUST return `https://calendar.google.com/calendar/render` with a query of exactly `action` `TEMPLATE`, `text` `e.Title`, `dates` `e.Start` and `e.End` in UTC in the layout `20060102T150405Z` joined by `/`, `details` `e.Description` and `location` `e.Location`; and `entry.Outlook(e)` `https://outlook.office.com/calendar/0/deeplink/compose` with a query of exactly `path` `/calendar/action/compose`, `rru` `addevent`, `subject` `e.Title`, `startdt` and `enddt` `e.Start` and `e.End` in UTC in the layout `2006-01-02T15:04:05Z`, `body` `e.Description` and `location` `e.Location`; each value as `url.QueryEscape` spells it with every `+` replaced by `%20`, so that no link holds a space or a `+` and the query reads back as the same values.
- R-VKLA-VXXF: `entry.File` MUST return a valid iCalendar object (RFC 5545) of one event that has the entry's `UID`, its `Start` and `End` in UTC, and its `Title`, `Location` and `Description` as summary, location and description, and that names no method, organizer or attendee, so that no calendar asks for an answer.
