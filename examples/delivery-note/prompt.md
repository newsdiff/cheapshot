You are given an `order`, each line with its `id` and the goods, and the `note` a warehouse wrote when the delivery arrived. Say for each line of the order what the note says about it.

- `order_line`: the `id` of the line.
- `state`: `complete`, `short` (fewer arrived) or `damaged`.
- `remark`: what is missing or damaged, in a few words; empty when the line is complete.
- `first_words`, `last_words`: the first and the last two or three words of the sentence of the note that says so, copied exactly; both empty when the note does not name the line, which makes it complete.

Compact JSON in this shape, every key always present:

{"lines":[{"order_line":"o1","state":"short","remark":"...","first_words":"...","last_words":"..."}]}
