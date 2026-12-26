# Delivery semantics

The queue hands a job to workers until one settles it or its attempts run out. An attempt is not a delivery. A worker can die after its claim and before its request, and that attempt is still spent. If this happens on the last permitted attempt, the job is dead-lettered and the receiver may never have seen it. So the receiver gets a request at least once only if some attempt survives long enough to send one.

A stable key turns repeated delivery into one ledger entry, but only because this receiver cooperates.

## Failure matrix

| First attempt stops | Worker knows | Ledger after attempt 1 | Retry without a key | Retry with the same key |
|---|---|---:|---|---|
| before sending | nothing, it is dead | 0 | writes the only entry | writes the only entry |
| connection closed before the write | no response | 0 | writes the only entry | writes the only entry |
| connection closed after the write | no response | 1 | writes a second entry | finds the first entry |
| after the response, before the acknowledgement | nothing, it is dead | 1 | writes a second entry | finds the first entry |
| paused past its lease | success, but its acknowledgement is refused | 1 | writes a second entry | finds the first entry |

The second and third rows give the client the same error. A timeout leaves the same doubt: the client stops waiting, and the server may still finish. No client-side check can separate these cases. The client must retry safely or ask the server.

## Why this is not exactly-once execution

The effect happens in one system and the acknowledgement in another. A crash can always fall between them. The system then either repeats the request and risks a second effect, or gives up and risks none.

Here the ledger row is the effect. The key and the row commit together, so repeating the request has no further effect. An action outside that transaction, such as sending an email or calling another API, does not get this protection. The receiver would need that service to accept a key too, or a way to look up and reconcile the outcome.

A lease does not help. It decides which worker may acknowledge a job. It cannot recall a request that already reached the receiver.

## What the keyed result assumes

- **The key names the request, not the attempt.** The worker sends the job ID on every attempt. A key per attempt records twice (`TestPerAttemptKeyScopeRecordsTwice`).
- **The receiver keeps the key longer than any retry can arrive.** This ledger never deletes keys. If a key is forgotten, a late retry records again (`TestForgottenKeyRecordsTwice`).
- **Keys are unique across every sender that shares the ledger.** Here one workload owns the ledger. In a shared service, two customers could choose the same key, so the key must be scoped to the account.
- **A reused key carries the same payload.** A different request ID or amount returns 409 and writes nothing. The worker dead-letters that job, because a retry cannot succeed.
- **The check and the write are atomic.** A unique constraint decides, not a read followed by an insert. Sixteen simultaneous requests with one key leave one entry (`TestSimultaneousRequestsRecordOneEntry`).

## Retry rules

| Outcome | Queue action |
|---|---|
| 200 that says whether the entry was recorded | acknowledge |
| 4xx | dead-letter |
| 5xx, timeout, closed or refused connection, unclear or oversized reply | release, then retry after 100 ms |
| worker death | retry after the lease expires |
| last attempt fails or its lease expires | dead-letter |

A dead-lettered job says nothing about the ledger. It may have an entry, because an attempt can write and lose its response. It may have none, because no attempt reached the write. This batch allows one attempt per job and shows both:

```sh
./bin/redelivery batch --jobs 100 --fault-rate 1 --max-attempts 1 --lease 500ms
```

It reports 100 dead jobs, of which 51 have no entry (`missing records`).

The retry delay is constant. A production queue should add backoff and jitter. The request timeout is half the lease in batches, so a worker normally learns the outcome while it still holds the job.

## Retries hidden in the HTTP client

Go's `net/http` transport resends a request on its own when a reused connection closes and the request looks safe to repeat. An `Idempotency-Key` header makes a POST look safe. The receiver would then see two requests for one recorded attempt.

The worker opens one connection per attempt, which prevents this. `TestDefaultTransportHidesARetryOnReusedConnections` shows both behaviors.
