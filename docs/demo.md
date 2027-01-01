# Demo script

Start with `make demo` and open the printed URL in a window at least 1,100 pixels wide. The page opens at step 7 of 15 with the receiver hidden. The whole demo takes about 45 seconds.

| Time | Do | Say |
|---:|---|---|
| 0 s | Point at the two amber marks. | Two workers sent the same request. Both lost the connection. The client sees the same error twice. |
| 8 s | Select **Reveal receiver**. The titles now name the difference. | A closed the connection before writing. B had already written the entry. |
| 16 s | Press **Play**. It runs to the end in 8 seconds. | Neither worker can know that, so both retry. |
| 26 s | Point at the ledger line. | A has one entry. B has two. The retry was correct for A and wrong for B. |
| 31 s | Under **Compare**, choose *Connection closed after the write*. The receiver stays visible, and the page returns to the failure. Drag the slider to the end. | The same failure without a key in A and with a stable key in B. |
| 38 s | Point at the outlined *same key* mark in run B. | The receiver recognized the key and wrote nothing. One request, two attempts, one entry. |
