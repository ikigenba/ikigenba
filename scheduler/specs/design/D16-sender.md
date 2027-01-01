# D16-sender

The sender takes every email the scheduler sends, tries it until Gmail has it and gives up after a day. Whatever makes an email due (`D07-calls`) hands it over once and is done with it: retry, doubt and giving up are settled here, by one set of rules for every kind. What an email says is in `D08-mails`.

An email is handed over when it is recorded as waiting, in the same change of the records that causes it, so a crash leaves both or neither. It is written at that moment, and every try sends that message. Nothing about the call is looked at afterwards and nothing cancels an email: one that comes late, after a cancellation or a move, says what was true when it was handed over. Emails are not kept in order either, so after an outage a reminder can arrive before the email with the new time.

## Trying and giving up

An email is tried at once and, when that fails, again 2 minutes later, then after a delay that doubles up to an hour. These are the **sender's delays**, and removing an event from the calendar uses them too (`D07-calls`). Why it failed makes no difference: an outage, a refusal of the scheduler and a refusal of the message can each pass.

The day's limit is judged after a try. So an email that the scheduler finds still waiting after a stop of more than a day gets one more try.

A few emails are sent at the same time, so that one Gmail is slow to take holds up no other. Each is in memory only while it is being sent, which is what the limit on their number bounds.

Confirm makes the first try of its scheduled email itself, because the visitor waits for what comes of it. The sender has that email only once the call is scheduled (`D07-calls`), and goes on from that try.

## When nobody knows

An email may have gone out although no answer came, or a crash came before the answer was noted. Gmail's send has no key that would tell a repeat. So such an email is tried once more and then left: two are better than none, and more would only trouble the visitor. A try that surely sent nothing does not count towards the two. A stop lets Gmail finish taking an email, so an ordinary restart repeats none.

## What the owner sees

When the visitor was not sent the email with a call's time and link, the owner is shown so on that call, so that he can call or write. A refusal of the message shows it at once, though the email is still tried; an outage or a refusal of the scheduler shows it only when the email is given up. A later email takes the mark away when it says what it would say of the call now; one written before the length or a text changed leaves it, which errs towards him writing.

How the last contact with Gmail went is kept for his screen and his agents (`D07-calls`), and decides nothing here. The scheduler's access allows no question that would test Gmail without sending something, so only an email shows that it refuses or works again. A refusal of one message says nothing against Gmail.

## REQUIREMENTS

- R-HHS3-V9CA: Scheduler's design defines a **waiting email** as one that was handed over and is neither sent, given up nor dropped; one that is due, as it is when handed over unless a confirmation made its first try, MUST be tried at once, also while other emails fail or get no answer, as long as fewer than `calls.SendAtOnce` waiting emails are being tried, and never more than that at the same time.
- R-DT5Q-M45N: Every try of a waiting email MUST send the message written when it was handed over, byte for byte, also after a restart and after its booking was moved or cancelled.
- R-HJ00-912Z: A waiting email whose try did not succeed, because Gmail refused the message, refused the scheduler itself or gave no usable answer, MUST, unless it is given up, be due again after the **sender's delays**, which are 2 minutes after the first try, a confirmation's own included, and after each further one twice the delay before, at most an hour, a restart in between changing none of them.
- R-DVLJ-DNN1: A waiting email MUST be given up, and never tried again, after the first try that does not succeed and whose next one would be due later than `store.SendFor` after the email was handed over, and not for its age before such a try.
- R-HK7W-MSTO: A waiting email MUST be given up, and never tried again, once two of its tries, a confirmation's own counting like any other, may each have sent it: a try that failed with `google.ErrMaybeSent`, or one that a crash or the end of a stop cut off.
- R-HLFT-0KKD: An email that Gmail answered with success MUST NOT be sent again after a stop and a new start, also when the stop was asked for while Gmail was taking it and that answer came within `DRAIN_SECONDS`.
- R-M96Z-B4ZV: A waiting email of a kind this release does not have MUST be dropped unsent.
- R-DZ98-IYV4: An email that the release before left waiting, of a kind this release has, MUST be handed over once, when this release first starts on its records.
- R-E0H4-WQLT: `Booking.NotSent` MUST be true of a call from the time Gmail refuses a waiting `store.MailScheduled` or `store.MailMoved` of it for what the message is, or the sender gives one up, until an email with the call's time and Meet link was sent to its visitor, and no other failure sets it.
