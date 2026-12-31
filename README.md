# Booking confirmation delivery

If the guest gets the code but the receipt gets lost, I resend the same code. The device recognizes the reservation ID and replies again without showing another message.

## HOW TO RUN

Run from the project folder with Go 1.22+ on Linux, macOS or Windows.

```sh
go test ./...
go run .
```

Open [the front desk](http://localhost:3000) and use a new reservation ID.

1. Turn **Online** off, select **Drop next receipt** and click **Create booking**.
2. After the first attempt, turn **Online** back on.
3. Watch **Awaiting receipt** change to **Confirmed**. The inbox should still have one message. Click its code to see the booking.

In Bash, run the POST first. Once the message arrives, use its code in place of `CODE`.

```sh
curl -i -H 'Content-Type: application/json' -d '{"reservationId":"R124","guest":"bea@example.com"}' http://localhost:3000/bookings
curl http://localhost:3000/devices/bea@example.com
curl http://localhost:3000/CODE
curl http://localhost:3000/desk/stats
```

### Change a pending contact

Turn **Online** off for a new email, create the booking, then click **Edit contact** on its row. Enter `+12025550123` and save. The SMS inbox gets the code. Reconnect the original email and check that its inbox stays empty.

`guest` accepts an email or an international number (`+` and 7–15 digits, first digit nonzero). Both channels are simulated. To try the same switch over HTTP, use a fresh ID.

```sh
curl -X PUT -H 'Content-Type: application/json' -d '{"offline":true}' http://localhost:3000/devices/lee@example.com
curl -H 'Content-Type: application/json' -d '{"reservationId":"R125","guest":"lee@example.com"}' http://localhost:3000/bookings
curl http://localhost:3000/bookings/R125/contact
curl -X PUT -H 'Content-Type: application/json' -d '{"guest":"+12025550123","version":1}' http://localhost:3000/bookings/R125/contact
```

The desk serializes contact edits and delivery. A saved edit keeps the code, advances the version and makes the new destination eligible on the next tick. Repeating the current destination is safe. A stale edit to a different destination returns 409.

The simulated device acknowledges when it saves the message (`received`). The server marks it `confirmed` when the receipt gets back. Even if that receipt is lost, the device already has the code, so redirecting it would send a second copy. That edit returns 409. Real SMS and email providers would need an equivalent acceptance guarantee.

### Tests

The [model test](model_test.go) checks all 32,768 five-step sequences of eight actions. The [contact tests](contact_test.go) cover stale edits, write failures and lost receipts across restarts. The [journal test](journal_test.go) combines a lost receipt with a partial write.

```sh
go test -race ./...
go test -bench=. -benchmem
```

Run the race detector where supported. The benchmarks measure a booking through receipt on disk and a retry in memory. For disk timings, use a disk-backed temporary directory.

On the original version I ran a five-minute localhost test on a Linux VPS at 20 new bookings, 20 repeat POSTs and 20 lookups per second. After restart, all 6,001 codes, including one from setup, still matched their bookings and appeared once in the right inbox.

## ASSUMPTIONS

- One guest per reservation ID. POST returns 201 for a new booking, 200 for a repeat or 409 for a different guest. The random five-character code stays out of the response.
- One goroutine handles reads and writes via a channel, checks for code collisions and stores each booking as pending. After 16 collisions or five seconds in line, POST returns 503. Retry with the same ID.
- The server retries after 1, 2, 4 and then every 8 seconds until the device acknowledges delivery.
- Pending deliveries resume on restart. `/desk/stats` counts attempts, retries and failed writes since startup.
- One writer locks `bookings.log`. If a write fails, fix storage and restart. An incomplete first record needs manual review.

## NOT BUILT

Delivery is local. Use synthetic guests. There's no database, login or external provider. The desk lists 50 recent bookings, but storage grows because older codes stay valid.

Batching writes was faster in an isolated disk test. I kept three separate syncs to make recovery easy to follow. The server saves the booking before replying, the device saves the message before acknowledging it, and the server saves the receipt before it stops retrying.

## AI LOG

I used Codex for design, code, tests and documentation, including the contact change. GPT-6.3 Astra reviewed the original retry model. Claude Code flagged Windows recovery and reconnect delays. Both fixes passed the checks that exposed the problems.

## TIME SPENT

Original challenge: about 2 hours, including the brief, design, implementation, testing and packaging.
