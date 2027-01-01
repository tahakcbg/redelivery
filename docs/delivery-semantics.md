# Delivery semantics

The queue keeps handing a job to workers until one settles it or its attempts run out. An attempt does not have to reach the receiver. A worker can die after its claim and before its request, and that attempt is still spent. If this happens on the last permitted attempt, the job is dead-lettered and the receiver may never have seen it. At-least-once delivery therefore only holds if some attempt survives long enough to send a request.

With a stable key, repeated deliveries leave one ledger entry, but only because this receiver cooperates.

## Failure matrix

| First attempt stops | Worker knows | Ledger after attempt 1 | Retry without a key | Retry with the same key |
|---|---|---:|---|---|
| before sending | nothing, it is dead | 0 | writes the only entry | writes the only entry |
| connection closed before the write | no response | 0 | writes the only entry | writes the only entry |
| connection closed after the write | no response | 1 | writes a second entry | finds the first entry |
| after the response, before the acknowledgement | nothing, it is dead | 1 | writes a second entry | finds the first entry |
| paused past its lease | success, but its acknowledgement is refused | 1 | writes a second entry | finds the first entry |

The second and third rows give the client the same error. After a timeout it knows just as little, because the server may still finish after the client stops waiting. No client-side check can separate these cases. The client has to make its retry safe or ask the server.

## Why this is not exactly-once execution

The effect happens in one system and the acknowledgement in another, and a crash can always fall between them. After that, either the request is repeated, with the risk of a second effect, or it is dropped, with the risk of none.

Here the ledger row is the effect. The key and the row commit together, so repeating the request has no further effect. An action outside that transaction, such as sending an email or calling another API, does not get this protection. The receiver would need that service to accept a key too, or a way to look up and reconcile the outcome.

A lease does not help here. It decides which worker may acknowledge a job, but it cannot recall a request that has already reached the receiver.

## What the keyed result assumes

- The key names the request, and the worker sends the same job ID on every attempt. With a new key per attempt, the receiver records twice (`TestPerAttemptKeyScopeRecordsTwice`).
- The receiver keeps the key longer than any retry can take to arrive. This ledger never deletes keys. If it forgot one, a late retry would be recorded again (`TestForgottenKeyRecordsTwice`).
- Keys are unique across every sender that shares the ledger. One workload owns the ledger here. In a shared service two customers could choose the same key, so you would have to scope keys to the account.
- A reused key carries the same payload. If the request ID or amount differs, the receiver returns 409 and writes nothing. The worker dead-letters that job, because a retry cannot succeed.
- The check and the write are atomic. The receiver relies on a unique constraint, since a read followed by an insert would leave a window for a second request. Sixteen simultaneous requests with one key leave one entry (`TestSimultaneousRequestsRecordOneEntry`).

## Retry rules

| Outcome | Queue action |
|---|---|
| 200 that says whether the entry was recorded | acknowledge |
| 4xx | dead-letter |
| 5xx, timeout, closed or refused connection, unclear or oversized reply | release, then retry after 100 ms |
| worker death | retry after the lease expires |
| last attempt fails or its lease expires | dead-letter |

You cannot tell from a dead-lettered job what is in the ledger. There may be an entry, if an attempt wrote it and lost the response, or none, if no attempt got as far as the write. This batch allows one attempt per job and shows both:

```sh
./bin/redelivery batch --jobs 100 --fault-rate 1 --max-attempts 1 --lease 500ms
```

It reports 100 dead jobs, of which 51 have no entry (`missing records`).

The retry delay is constant. A production queue should add backoff and jitter. The request timeout is half the lease in batches, so a worker normally learns the outcome while it still holds the job.

## Retries hidden in the HTTP client

Go's `net/http` transport resends a request on its own when a reused connection closes and the request looks safe to repeat. An `Idempotency-Key` header makes a POST look safe. The receiver would then see two requests for one recorded attempt.

The worker opens one connection per attempt, which prevents this. `TestDefaultTransportHidesARetryOnReusedConnections` shows both behaviors.
