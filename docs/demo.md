# Demo script

Start with `make demo` and open the printed URL. About 45 seconds.

| Time | Do | Say |
|---:|---|---|
| 0 s | Point at the two amber marks. | Two workers sent the same request. Both lost the connection. The client sees the same error twice. |
| 8 s | Select **Reveal receiver**. | The receiver tells a different story. A wrote nothing. B had already written the entry. |
| 16 s | Press **Play**. | Neither worker can know that, so both retry. |
| 26 s | Point at the ledger line. | A has one entry. B has two. The retry was correct for A and wrong for B. |
| 31 s | Under **Compare**, choose *Connection closed after the write*. Drag the slider to the end. | The same failure, with and without a stable key. |
| 38 s | Point at the outlined mark in run B. | The receiver recognized the key and wrote nothing. One request, two attempts, one entry. |
