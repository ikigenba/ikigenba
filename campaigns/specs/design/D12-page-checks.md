# D12-page-checks

A link may lead only to a page of the owner's site, and only to one that opens. `internal/checks` decides both. A page is checked when someone sets it (`D08-tools`, `D13-tracking-tools`), and one that doesn't open is refused with the reason; from then on it is checked in the background for as long as anything uses it. `D11-tracking-ids` keeps how the checks went and when the next is due.

## Which pages

The **homepage** is the setting `CAMPAIGNS_DEFAULT_DESTINATION` (`D01-layout-and-run-seam`). A page is **allowed** when it has the homepage's scheme and host and isn't the site's tracking page or campaigns' own old address for one, `/c/` or `/t/` or anything below them: a link that led there would go round, and a check of it would count as a visit. A page outside that an earlier release accepted is never asked for; it fails its check with the reason `outside`, and until then no link leads to it either (`D06-links`).

## The one outside request

Besides what an email asks of Google (`D15-email`), campaigns makes one kind of request outside the suite, and this is it: a `GET` for an allowed page. It sends nothing about anyone. It passes when it ends in a 200 of HTML that isn't empty, after at most three redirects, each to an allowed page, within five seconds in all, of which it reads at most 64 KB. It says what it is in its `User-Agent`, and carries one fixed visitor cookie, so that the site's own count of its visitors has one more and not one a day for each page.

## The pass

Once a minute `Run` begins a pass (`D03-serve`). It asks the store for the pages due, a batch at a time, those never checked first and then the longest due, checks them one after another and records each. When the database fails the pass ends, and the next one goes on. It writes nothing: a failing page shows on the ids that use it, nobody is sent a message, and a database that is down is told by everything else.

## What it holds

One batch of at most 100 addresses, and of one page at a time at most one read's buffer: what is read is counted and dropped.

## Recorded decisions

- **The check is of the page alone.** It runs no script and fetches nothing the page names.
- **A page is asked for as a visitor's browser would, through the site's public address**, since that is the thing that can fail.
- **The reason is a word.** The tools turn it into a sentence. Neither names the address or what the site answered.
- **The proxy variables of the environment are not read.** campaigns reads no variable but its own (`D01-layout-and-run-seam`).

## REQUIREMENTS

- R-ZHPI-VGB3: The `internal/checks` package, imported from the path `github.com/ikigenba/ikigenba/campaigns/internal/checks` with the package name `checks`, MUST export `type Checker`, `func New(client *http.Client, homepage string) *Checker`, the methods `Allowed(page string) bool` and `Check(ctx context.Context, page string) string` of `*Checker`, `func Client() *http.Client` and `func StartPass(ctx context.Context, st *store.Store, c *Checker) <-chan struct{}`, `store` being campaigns' `internal/store`; and the constants `Timeout = 5 * time.Second`, `MaxRedirects = 3`, `MaxBody = 65536`, `MaxPage = 2000`, `BatchSize = 100`, `UserAgent = "ikigenba-campaigns page check"`, `Cookie = "ikigenba_visitor=vis_0000000000000000"`, `ReasonOutside = "outside"`, `ReasonUnreachable = "unreachable"`, `ReasonStatus = "status"`, `ReasonRedirect = "redirect"` and `ReasonNotHTML = "not_html"`.
- R-ZIXF-981S: `Allowed(page)` MUST be true exactly when `page` is 1 to `MaxPage` bytes, each in `0x21` to `0x7E` and none a `\`, `url.Parse` accepts it, it has no user information, its scheme and its `Host` are the homepage's without regard to case, and `path.Clean("/" + p)`, `p` being its decoded path, is neither `/c` nor `/t` and begins neither `/c/` nor `/t/`; so that with the homepage `https://michaelgreenly.dev/` it is true for `https://michaelgreenly.dev/`, `https://michaelgreenly.dev` and `https://michaelgreenly.dev/schedule/?a=b`, and false for `http://michaelgreenly.dev/`, `https://michaelgreenly.dev:8443/`, `https://www.michaelgreenly.dev/`, `/schedule/`, `https://michaelgreenly.dev/c/?t=x`, `https://michaelgreenly.dev/a/../c/` and `https://michaelgreenly.dev/%63/`.
- R-ZK5B-MZSH: `Check(ctx, page)` MUST return `ReasonOutside`, sending nothing, when `Allowed(page)` is false; and otherwise ask for it and follow each answer of status 301, 302, 303, 307 or 308 to its `Location`, resolved against the address asked, and return: `ReasonRedirect` when that is missing, isn't allowed or would be the redirect after `MaxRedirects`, without asking for it; `ReasonStatus` when the last answer's status is not 200; `ReasonNotHTML` when its media type is not `text/html` or its body is empty; `ReasonUnreachable` when an answer, or the part of a body it reads, can't be had; and the empty string, which is a **pass**, otherwise; so that a page behind three redirects passes and one behind four doesn't, and a redirect to `/c/` or to another host is never followed.
- R-ZLD8-0RJ6: Every request of a `Check` MUST be a `GET` with no body, sent through the client's `Transport`, with exactly the headers `User-Agent` `UserAgent`, `Cookie` `Cookie` and `Accept` `text/html` set by campaigns, whatever the `ctx` carries, and a context that ends within `Timeout` of the first; and a `Check` MUST read at most `MaxBody` bytes of a body, and close it; so that a page whose body never ends passes. A nil client MUST answer every allowed page `ReasonUnreachable`.
- R-ZML4-EJ9V: `Client()` MUST return a client that asks no proxy whatever `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY` name.
- R-ZNT0-SB0K: `StartPass(ctx, st, c)` MUST return at once a channel it closes when the pass has ended, and check with `c` each page `st.DuePages(ctx, BatchSize)` returns, one at a time and in order, giving `st.PageChecked` each result before the next check begins, until `DuePages` returns none; so that `BatchSize + 1` pages due are each checked once in one pass. A store error MUST end the pass. Once `ctx` is done it MUST begin no check and record nothing, a check cut off by it included.
