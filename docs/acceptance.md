# Acceptance matrix

Go tests run with `make race`, unit tests with `make check-web` and browser tests with `make browser`. Test files sit next to the code they cover. Browser tests are in `web/tests/inspector.spec.ts`.

## Failure points

| Behavior | Verified by |
|---|---|
| A run without faults and four failure points under two key policies, with exact event order | `TestBaselineOutcomes` |
| Six runs match the steps in `internal/lab/testdata/node-reference.json`, recorded from an earlier Node.js version | `TestOutcomesMatchNodeReference` |
| Both closed connections look identical to the client | `TestClosedConnectionsLookIdenticalToTheClient` |
| The first request reached the intended checkpoint | `TestClosedConnectionReachesItsCheckpoint` |
| A resumed worker cannot acknowledge after its lease expired | `TestOverlappingWorkerCannotAcknowledgeAfterExpiry` |
| The HTTP client does not hide a retry | `TestClientNeverRepeatsARequestOnAReusedConnection`, `TestDefaultTransportHidesARetryOnReusedConnections` |
| A resumed worker uses the new logical time | `TestResumedWorkerSettlesAtTheNewTime` |
| Logical time stops exactly at lease expiry and retry time | `TestLogicalClockAdvancesExactlyToRetry` |

## Queue

| Behavior | Verified by |
|---|---|
| A lease hides a job until it expires | `TestLeaseHidesJobUntilExpiry` |
| Settling needs the current token and an unexpired lease | `TestSettlingRequiresCurrentUnexpiredClaim` |
| A lease starts when the lock is held | `TestWaitingForTheLockDoesNotConsumeTheLease` |
| Attempt history records expiry and settlement | `TestAttemptHistorySurvivesReclaimAndSettlement` |
| Release delays the retry, and the last attempt dead-letters | `TestReleaseDelaysRetryAndExhaustsAttempts`, `TestReapBuriesOnlyExpiredFinalAttempts` |
| Concurrent claims never share a job | `TestConcurrentClaimsNeverShareAJob` |
| Pending work and claims survive reopening | `TestReopenKeepsPendingWorkAndClaims` |
| Enqueue is atomic | `TestEnqueueIsAllOrNothing` |
| A wait for the lock can be abandoned without blocking others | `TestAbandonedWaitAtTheGateBlocksNobody` |
| An expired or abandoned wait never opens the gate for a third writer | `TestExpiredOperationLeavesTheCurrentWriterItsGate`, `TestAbandonedWaitNeverReleasesALaterHolder` |
| One queue handle admits one writer at a time, and a free gate needs no timeout | `TestOneInstanceAdmitsOneWriter`, `TestFreeGateNeedsNoTimeout` |
| Closing during a wait leaks no goroutine, file or lock | `TestClosingDuringAWaitLeaksNothing` |
| A transaction that ran out of time says so | `TestExpiredTransactionNamesItsCause` |
| An idle worker does not take the write lock | `TestIdleWorkerDoesNotTakeTheWriteLock` |
| An idle worker rests until its next job is due, and wakes early for a retry, the last settled job or a drain | `TestIdleWorkerRestsUntilItsJobIsDue`, `TestIdleWorkerHearsOfChanges`, `TestDrainingEndsARest` |
| A full disk rolls the write back, and a retry succeeds | `TestFullDatabaseRollsBackAndRecovers` |
| State transitions match an independent model | `FuzzQueueMatchesModel` |
| A blocked writer reports busy and later recovers | `TestSecondWriterReportsBusyThenRecovers` |
| Bundled SQLite has the WAL fix, and durability settings apply | `TestBundledVersionHasWALResetFix`, `TestOpenAppliesDurabilityPragmas` |

## Receiver

| Behavior | Verified by |
|---|---|
| Simultaneous requests with one key leave one entry | `TestSimultaneousRequestsRecordOneEntry`, `TestConcurrentHandlesRecordAKeyOnce` |
| Keys survive reopening, and a different payload conflicts | `TestKeySurvivesReopenAndRejectsDifferentPayload`, `TestReusedKeyWithDifferentPayloadConflicts` |
| A per-attempt key or a forgotten key records twice | `TestPerAttemptKeyScopeRecordsTwice`, `TestForgottenKeyRecordsTwice` |
| Malformed and oversized requests change nothing | `TestMalformedRequestsLeaveNoTrace` |
| A stalled request is closed and changes nothing | `TestStalledRequestIsClosedWithoutAnEntry` |
| A full ledger keeps its entries and records again when it has space | `TestFullLedgerRefusesTheEntryUntilThereIsSpace` |
| Only a reply that says whether the entry was recorded acknowledges the job | `TestOnlyAValidReplyIsAccepted`, `TestUnclearReplyNeverAcknowledges` |

## Batches and processes

| Behavior | Verified by |
|---|---|
| Each request is checked by ID, count and units against the workload | `TestBatchRecordsEachRequestIndependently` |
| Exhausted retries dead-letter, with the entry count each fault implies | `TestExhaustedRetriesAreDeadLettered` |
| Cancellation drains workers, and the batch resumes from both files | `TestInterruptedBatchResumesFromBothStores` |
| SIGINT, SIGTERM, SIGHUP and SIGKILL leave no worker behind, and the batch resumes | `TestSignalsStopWorkersAndBatchResumes` |
| Workers waiting for the gate or for SQLite stop on a first signal, a second signal or the deadline, and the batch resumes | `TestShutdownWhileWorkersWaitForTheQueue` |
| A stuck worker is killed on a second signal or at the deadline, and the partial trace is saved | `TestStuckWorkersDoNotBlockShutdown` |
| A closed output pipe still removes temporary files | `TestClosedOutputStillCleansUp` |
| A finished batch can be repeated | `TestFinishedBatchCanBeRepeated`, *a finished batch that is repeated still opens* |
| A worker killed from outside is replaced, three times per slot | `TestBatchReplacesAnUnexpectedlyKilledWorker`, `TestWorkerSlotStopsAfterThreeRestarts` |
| Planned kills do not use up restarts | `TestPlannedKillsDoNotUseUpRestarts` |
| Workers stop when the coordinator disappears | `TestWorkerStopsWhenCoordinatorDisappears` |
| Broken, failing and hung workers end the run with their error | `TestBrokenWorkersFailTheScenario`, `TestCancellationStopsAHungScenarioWorker`, `TestWorkerThatCannotStartFailsTheBatch` |
| A data directory has one user and one workload | `TestDataDirectoryIsExclusive`, `TestDataDirectoryRejectsOtherWorkloads`, `TestOnlyOneBatchPreparesAWorkspace` |
| Every policy is checked and locked before any worker starts | `TestEveryWorkspaceIsCheckedBeforeAnyRuns`, `TestWaitingPolicyStaysLocked`, `TestCancellationDuringChecksStartsNothing` |
| A run stopped between two policies resumes | `TestInterruptionBetweenPoliciesIsResumed` |
| If the second policy fails, the results of the first are kept | `TestFinishedPolicySurvivesAFailureOfTheNextOne`, `TestFailureOfOnePolicyKeepsTheResultsOfTheOther`, `TestFailedSaveDoesNotHideAFailedPolicy` |
| Missing, empty, damaged or contradicting state is refused, and its records are kept | `TestDamagedWorkspacesAreRefusedUnchanged`, `TestInaccessibleStateIsRefusedAndKept` |
| An interrupted preparation with ledger entries, attempts or missing jobs is refused before any workspace changes | `TestInconsistentPreparationIsRefusedUnchanged`, `TestEveryWorkspaceIsCheckedBeforeAnyRuns` |
| Wrong keys, units, attempt limits, attempt histories, job states and due times are refused unchanged | `TestContradictingStoresAreRefusedUnchanged` |
| An entry whose acknowledgement was lost is retried, and only a key prevents a second one | `TestLostAcknowledgementIsRetriedOnResume` |
| An interrupted preparation is finished | `TestInterruptedPreparationIsFinished`, `TestEmptyWorkloadRecordStartsANewBatch` |
| A trace cannot replace batch state under any path or link, even in a partly prepared directory | `TestTraceNeverReplacesBatchState`, `TestTraceNeverReplacesAnIncompleteWorkspace`, `TestTraceCannotTakeThePlaceOfAPolicyDirectory` |
| Other destinations stay valid, also through a link | `TestTraceMayUseAReservedNameElsewhere`, `TestTraceIsWrittenThroughALink`, `TestSavingATraceLeavesOtherHardLinksAlone` |
| Limits are enforced, and a seed fixes the workload | `TestBatchLimits`, `TestSeedFixesWorkload` |

## Traces and commands

| Behavior | Verified by |
|---|---|
| Go and TypeScript agree on shared valid and malformed files | `TestDecodeMatchesSharedCases`, `trace.test.ts` |
| Limits and references hold for documents built in memory | `TestValidateRejectsWhatFixturesCannotExpress` |
| Exactly 500,000 events are accepted | `TestEventLimitIsExact`, *accepts exactly the event limit* |
| Any accepted input can be written and read again | `FuzzDecode`, `TestEncodeRefusesTracesItCannotReadBack` |
| Summaries separate missing records from duplicates | `TestSummarizeSeparatesMissingAndDuplicateRecords` |
| `run`, `verify`, `help` and `version` work | `TestRunSavesATraceThatVerifyReproduces`, `TestEveryScenarioAndPolicyRuns`, `TestHelpAndVersion` |
| Bad usage and unreadable files give a clear error and exit code | `TestUsageErrors`, `TestUnreadableTracesFailClearly`, `TestUnwritableTracePathFails` |
| `demo` and `inspect` serve a trace and stop on SIGINT | every browser test, `TestServeStopsDespiteAnUnusedConnection` |

## Inspector

| Behavior | Verified by |
|---|---|
| Opens on identical failures, then reveals different ledgers | *opens on two identical client failures and reveals different ledgers* |
| Each comparison ends with the recorded counts | *every fault ends with the recorded number of entries* |
| The headline claims no more than the workers saw, and a shared step names both receiver results | *ends ... without claiming more than the workers saw*, *a shared step explains both receivers* |
| The ledger of a resumed job is shown only when the trace settles it | *knows the ledger of a resumed job only when the session shows it*, *a finished batch that is repeated still opens* |
| Future and hidden events stay hidden | *stepping hides outcomes that have not happened*, *hidden receiver steps do not leak into the page* |
| Titles, log and details do not tell two write points apart until the receiver is revealed | *the runs cannot be told apart until the receiver is revealed* |
| Play, pause, step, scrub and shortcuts | *playback runs to the end and stops*, *keyboard shortcuts step, play and reveal* |
| Timeline, log and run selector | *timeline columns, log rows and the run selector select events* |
| A new trace or comparison resets the run choice, filters, reveal and step | *opening another trace resets the run choice, filters and reveal*, *changing the comparison or job starts at its own failure* |
| Batch overview, job filters and the full event log | *a batch can be scrubbed and filtered without losing events* |
| An empty inspector offers the included demo | *an empty inspector opens the included demo* |
| Empty, corrupt and unknown files, and recovery from them | *an empty inspector opens a file and explains bad ones*, *a failed open keeps the current trace* |
| A new claim ends the previous lease, and an unrecorded end is drawn as such | *a new claim ends the previous lease in the ... fixture* |
| No page overflow and no column cut by the lane labels at ten widths from 360 to 1920 px | *layout fits ... pixels* |
| A phone keeps the failure named and one step away | *the end of a phone timeline still names the failure and leads back to it* |
| Fault and comparison names fit, and phones show timeline labels | *fault names fit the job list ...*, *comparison names are never cut*, *a phone shows the timeline labels ...* |
| Foreign hosts and non-read methods are refused | `TestForeignHostsAndMutationsAreRefused` |

## Manual checks

| Check | How |
|---|---|
| Appearance at normal and high density | open `examples/demo.json` and a batch trace at 1440, 820 and 390 px |
| Release archives | `make release` verifies them. Then run `scripts/smoke.sh dist/redelivery-OS-ARCH.tar.gz`. CI does both |
| A disk that is really full | run a 10,000-job batch with `--data` on a 4 MiB volume, then copy the directory to a larger one and resume |
| Speed | `make bench` |
