# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzSkillArguments` | `internal/adapters/inbound/a2a` | FuzzSkillArguments feeds ANY bytes as the raw `arguments` of every advertised skill, over the seeded read-only fixture. Never a panic; the answer is exactly one of a result or a problem; a problem is a client class (400/404/422),  |
| `FuzzParseSkillRequestText` | `internal/adapters/inbound/a2a` | FuzzParseSkillRequestText: any text in the first part is either a request naming a skill or a 400 malformed-request problem; never a panic and never both. |
| `FuzzToolArguments` | `internal/adapters/inbound/mcp` | FuzzToolArguments calls each read tool with arbitrary typed argument values over the seeded server: never a panic and never a protocol error; the answer is a structured result or an isError result whose text starts with a known pr |
| `FuzzToolRawArguments` | `internal/adapters/inbound/mcp` | FuzzToolRawArguments sends arbitrary bytes as the tool arguments: a protocol or tool error is fine, a panic, a hang or a success carrying an internal error is not. |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzContainsNULAgreesWithJSONStrings` | `internal/adapters/inbound/http` | FuzzContainsNULAgreesWithJSONStrings: containsNUL never panics on any bytes, and for a JSON string it agrees with the string itself (raw NUL byte or the \u0000 escape found; an escaped backslash followed by "u0000" is not a NUL). |
| `FuzzRoutes` | `internal/adapters/inbound/http` | FuzzRoutes sends arbitrary path segments, query, Idempotency-Key and body to every cart route of the real router over the in-memory store holding one cart: never a panic, never a 5xx for client input, and every answer is JSON, exc |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData drives the real use cases (in-memory store, one OPEN cart) with a well-formed CloudEvent around ANY data payload: it never panics and, with never-failing fakes, the outcome is handled (nil) or classifi |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes on the topic never panic a consumer and are skipped (nil). |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestPropValidIDMatchesItsDocumentedGrammar` | `internal/domain/shared` | TestPropValidIDMatchesItsDocumentedGrammar: ValidID accepts exactly 1..64 characters of A-Za-z0-9._:- starting with a letter or a digit. |
| `TestPropValidTextMatchesItsDocumentedRule` | `internal/domain/shared` | TestPropValidTextMatchesItsDocumentedRule: ValidTextN accepts exactly the non-empty, trimmed strings of at most `limit` characters without control characters. |
| `TestPropUTCNormalizesAnInstant` | `internal/domain/shared` | TestPropUTCNormalizesAnInstant: UTC is idempotent, lands in UTC on a whole microsecond, never moves the instant by a microsecond or more (and never forward), and keeps the zero time zero. |
| `TestPropInvalidAndCorruptNeverCrossSentinels` | `internal/domain/shared` | TestPropInvalidAndCorruptNeverCrossSentinels: a formatted cause keeps its own sentinel and never the other. |
| `TestPropCartMatchesModel` | `internal/domain/cart` | TestPropCartMatchesModel: any sequence of commands, valid or not, leaves the aggregate equal to the reference model (lines, quote, selections, version, state, events), every rejected command changes nothing, a closed cart is froze |
| `TestPropValidPrefixMatchesItsGrammar` | `internal/domain/cart` | TestPropValidPrefixMatchesItsGrammar: a destination prefix is 1 to MaxPrefixLen ASCII letters or digits. |
| `TestPropCreateAcceptsOnlyValidIdentity` | `internal/domain/cart` | TestPropCreateAcceptsOnlyValidIdentity: Create opens an empty OPEN cart at version 1 exactly when the ids are valid (the shopper is optional) and the instant is set; the creation instant is UTC micro-truncated. |
| `TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity` | `internal/domain/cart` | TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity: adding the same item twice merges into one line (decision H2) whose quantity is the sum, and a sum past MaxQuantity is rejected leaving the line as it was. |
| `TestPropComputeMatchesTheDocumentedArithmetic` | `internal/domain/estimate` | TestPropComputeMatchesTheDocumentedArithmetic: goods + delivery, tax rounded half up on that base, the total is their sum, the figures are never negative, a missing destination shows only the item subtotal, and Complete holds exac |
| `TestPropMoreOfAPricedLineNeverLowersTheSubtotal` | `internal/domain/estimate` | TestPropMoreOfAPricedLineNeverLowersTheSubtotal: raising a quantity or a price never lowers ItemsMinor or the total of an estimate with no delivery or tax to move (metamorphic check on the goods sum). |

## Not covered, and why

- Aggregates and consumers not listed above have example and BDD tests only; they are the next targets.
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Findings

- `decodeJSON` (REST) and the A2A `decodeStrict` accepted a body with a stray closing bracket (`{}}`) because `dec.More()` is false before `}`/`]`; fixed in its own commit, seeds in the fuzz targets.

## Observations (behaviour kept; not changed by this PR)

- **O1 - `AcceptRequotedOffers` on a cart without a destination bricks the cart.** `Cart.AcceptRequotedOffers` does not require a destination, but `Restore` (`checkQuoteState`) rejects "a quote needs a destination". So `POST /carts/{id}/delivery-requote-acceptances` on a fresh cart answers 2xx and stores a quote; every later load of that cart fails with `invalid snapshot` (500 for GET and every command). Reproduced through the use cases on the in-memory store. Found by `TestPropCartMatchesModel` (`Restore(Snapshot())` is the identity after every step). The fix is an API contract decision (reject with `ErrNoDestination`, or relax the `Restore` invariant), so the model does not drive the command in that one state (marked O1 in the test); every other state is covered.
- **O2 - unmatched routes answer chi's plain text.** A path no route matches (for example an empty line segment, `PUT /carts/c/lines/`) gets chi's `404 page not found` as `text/plain`, not `application/problem+json`; unsupported methods likewise get a bodiless 405. `FuzzRoutes` allows exactly those two answers and requires JSON everywhere else.
- Kafka consumers: with never-failing fakes every outcome of `HandleMessage` is `nil` or the poison classification (`errPoison`); no retryable error is allowed by the oracle (none found).
- The MCP server and the A2A agent expose reads only (ADR 0009), so their fuzz targets assert the 4xx/not-found classes and never `internal-error`.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
