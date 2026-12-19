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
| `FuzzQuoteAnswer` | `internal/adapters/outbound/deliverypromise` | Any status and body as delivery-promise's answer to `POST /delivery-quotes` (in-process RoundTripper, no listener): never a panic; 4xx is `ErrQuoteRejected`, any other non-2xx and an undecodable 2xx are `ErrDeliveryPromiseUnavailable`; a decoded quote has ascending unique groups, line numbers that name cart lines once per group, UTC instants and a set `QuotedAt`. |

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
| `TestPropCartMatchesModel` | `internal/domain/cart` | Model-based (upgraded in wave 2, see below): any sequence of commands, valid or not, leaves the aggregate equal to the reference model (whole snapshot and every getter, the full quote, selections, version, instants, loaded version), every refused command returns the documented error and changes nothing, every event is compared whole, getters, Snapshot and Restore share no memory with the caller, and Restore(Snapshot()) is the identity also for instants that come back in another zone. |
| `TestPropCartModelCoverage` | `internal/domain/cart` | Generator check of the cart model at rapid's default 100 checks (3 pooled runs): every action, every refusal kind and every state ran or was reached. |
| `TestCartServiceModelProp` | `internal/application/usecases` | Model-based test of the whole service over the in-memory adapters (see below). |
| `TestCartServiceModelPropCoverage` | `internal/application/usecases` | Generator check of the service model (3 pooled runs at 100 checks). |
| `TestPropConsumedFactsReplayToTheSameViews` | `internal/application/usecases` | Replay (class C): PurchasabilityView and EstimateView after a stream of consumed facts equal the reference (one-way flags, highest version wins); another arrival order with redelivered CloudEvents ids gives the same views and the same inbox. |
| `TestIdempotencyKeyRouterModelProp` | `internal/adapters/inbound/http` | Model-based test of the Idempotency-Key guard on the real router (see below). |
| `TestIdempotencyKeyRouterModelPropCoverage` | `internal/adapters/inbound/http` | Generator check of the router model at 100 checks. |
| `TestPropValidPrefixMatchesItsGrammar` | `internal/domain/cart` | TestPropValidPrefixMatchesItsGrammar: a destination prefix is 1 to MaxPrefixLen ASCII letters or digits. |
| `TestPropCreateAcceptsOnlyValidIdentity` | `internal/domain/cart` | TestPropCreateAcceptsOnlyValidIdentity: Create opens an empty OPEN cart at version 1 exactly when the ids are valid (the shopper is optional) and the instant is set; the creation instant is UTC micro-truncated. |
| `TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity` | `internal/domain/cart` | TestPropAddingAnItemTwiceSumsAndBoundsTheQuantity: adding the same item twice merges into one line (decision H2) whose quantity is the sum, and a sum past MaxQuantity is rejected leaving the line as it was. |
| `TestPropComputeMatchesTheDocumentedArithmetic` | `internal/domain/estimate` | TestPropComputeMatchesTheDocumentedArithmetic: goods + delivery, tax rounded half up on that base, the total is their sum, the figures are never negative, a missing destination shows only the item subtotal, and Complete holds exac |
| `TestPropMoreOfAPricedLineNeverLowersTheSubtotal` | `internal/domain/estimate` | TestPropMoreOfAPricedLineNeverLowersTheSubtotal: raising a quantity or a price never lowers ItemsMinor or the total of an estimate with no delivery or tax to move (metamorphic check on the goods sum). |

## Not covered, and why

- Every stateful aggregate and the main service have a model-based test now (section "Model-based coverage").
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Model-based coverage

Wave 2 (fleet rule section 1-2). Every package under `internal/domain/` and the use-case service, classified:

| Package | Class | What holds state / what is tested | Test |
|---|---|---|---|
| `internal/domain/cart` | A | The `Cart` aggregate: Create, AddLine, SetLineQuantity, RemoveLine, SetDestination, QuoteDelivery, SelectDelivery, AcceptRequotedOffers, AbandonInactive, CloseOnCheckoutCompleted, MergeInto, MarkPersisted, Snapshot/Restore | `TestPropCartMatchesModel` + `TestPropCartModelCoverage` (upgraded) |
| `internal/domain/estimate` | B | Pure `Compute` (goods + delivery + tax, half-up rounding) | wave-1 `TestPropComputeMatchesTheDocumentedArithmetic` (reference oracle) and `TestPropMoreOfAPricedLineNeverLowersTheSubtotal` (metamorphic); 100% mutation, no gap |
| `internal/domain/shared` | B | Value rules: `ValidID`, `ValidTextN`, `UTC`, `Invalid`/`Corrupt` | wave-1 grammar/oracle properties; 100% mutation, no gap |
| `internal/application/usecases` (commands, policies, query) | A (service) | The cart service over the in-memory store | `TestCartServiceModelProp` + coverage twin |
| `internal/application/usecases` (consumers) | C | PurchasabilityView and EstimateView fed by consumed facts | `TestPropConsumedFactsReplayToTheSameViews` |
| `internal/adapters/inbound/http` (Idempotency-Key guard) | A (adapter) | Stored answers per key (ADR 0011) | `TestIdempotencyKeyRouterModelProp` + coverage twin |
| `internal/adapters/outbound/deliverypromise` | D | delivery-promise's answer bytes | `FuzzQuoteAnswer` (new) |

**Cart model, upgraded.** The wave-1 model already drove every command with illegal inputs and checked Restore after
every step. Gaps closed: events were compared by name only (now every event is compared whole: header version and
instant, cart id, item, merged quantity, destination, group count, the previous change instant, the session id); the
quote was compared by group and offer counts (now the whole `Quote()`, line numbers, unavailable tiers, eligibility
flags, the requote rule "a group keeps its predecessor's line numbers, a single new group spans every line"); instants
were always UTC (the clock now moves in another zone with sub-microsecond parts, and Restore gets every instant
re-zoned); nothing checked aliasing (now the caller's quote and offers are scribbled after the call, and so are the
slices of Snapshot() and of the snapshot handed to Restore); `MarkPersisted`/`LoadedVersion`, `IdleSince` and the
offer-expiry boundary of `Readiness` were unchecked; merge targets never held a quote and never were the same cart
loaded twice. Quote refusals are single-fault corruptions (11 quote rules + 9 offer rules). There was no coverage
assertion: `TestPropCartModelCoverage` now requires every action, 33 outcomes (every refusal kind per command) and
the states OPEN with lines / full (100 lines) / quoted / selected / ready / expired, CHECKED_OUT, ABANDONED, MERGED.
Uniform commands leave a cart closed or unquoted most of the time, so an `advance` action (weight 4 of 19) runs the
next legal happy-path command through the same checked operations (lines, destination, a quote that breaks one rule
in a third of the draws, selections, a requote of the same groups or of one new group, the clock on an offer's exact
expiry, a terminal command). The plain property stays a single `rapid.Check`; the coverage twin pools three, because a
merge past MaxLines needs a full target and a cart holding a line that target lacks. Verified 0 misses in 200 runs.

**Service model.** `TestCartServiceModelProp` runs CreateCart, AddLine, SetLineQuantity, RemoveLine, SetDestination,
QuoteDelivery (scripted delivery-promise: a quote, an outage, an answer that breaks a cart rule), SelectDelivery,
MergeInto, the AbandonInactive and PurgeAbandonedCarts policies (with the clock on and around the 30-day bound and a
1-3 limit), the consumed item facts and CheckoutCompleted, and GetCart, over the in-memory store with its rolling-back
unit of work. The model is a map of carts, the purchasability rows (one-way catalogue flags, version-guarded prices)
and the consumed CloudEvents ids. After every step every stored cart's view (state, lines, destination, quote offers,
selections, version, last change, the item subtotal of the estimate) equals the model, a purged or never-created id is
not found, and the outbox holds exactly the expected events, which are encoded with the real Kafka encoder and decoded
with `cloudevents.Decode`: type `com.retailnetwork.storefront.shopping-cart.cart.<Event>`, subject = cart id, the
aggregate version, the topic, the count and the order. Delivery-promise is asked exactly once per quote, with the
caller's Idempotency-Key, the destination and the lines, and never for a closed or destination-less cart. A
redelivered CloudEvents id (item fact or CheckoutCompleted) changes nothing and publishes nothing. Ids minted by
CreateCart are asserted fresh, not predicted (a refused create may consume one). An `advance` action drives one OPEN
cart down the happy path, and the first two items are stocked through the consumer at start; the coverage twin
(3 pooled runs) requires 33 outcomes and the states quoted, selected, CHECKED_OUT, ABANDONED, MERGED, purged:
0 misses in 300 runs.

**Idempotency-Key model.** The Idempotency-Key guard is the inbound adapter's middleware, not a use case, so its model
runs the real router (`httptest.NewRecorder`, no listener) over the memory store, the memory idempotency store and the
real handlers. The model keeps which keys hold a stored answer and when. Every fresh POST (create, add line, quote,
merge) must store its answer exactly when it is a 2xx or a problem whose catalogue class (`httpadapter.Catalogue()`)
is FINAL or OUTCOME; a refused answer changes no cart and no outbox row; a 2xx add or quote publishes exactly one
CartLineAdded / CartDeliveryQuoted for the cart of the path (decoded as CloudEvents) and nothing else publishes. A
`retry` re-sends the previous request with the same key: inside the TTL (24 h, inclusive) it replays the stored status
and body byte for byte with `Idempotency-Replayed: true` and changes nothing; past the TTL or after a released answer
it runs again. A `reuse` sends the previous key to another wrapped route: 409 `idempotency-key-reused` and no change
while stored. A POST without a key is 400 `idempotency-key-required` and changes nothing; a PUT is not guarded.

**Replay (class C).** Facts of one item carry distinct versions (pricing's per-item sequence). Two equal versions with
different payloads would make the view order-dependent (first writer wins); pricing never sends that, so the
generator does not either. The service model still sends stale and equal versions on purpose and checks they are
ignored.

**Hand mutations** (`go test -overlay`, worktree untouched; every new property failed and shrank on its mutant, then
the mutant was reverted): 24 mutants in cart (requote line rule, unavailable tiers dropped, Restore without UTC,
merge keeping the target quote, CartAbandoned instant, CartLineAdded quantity, aliased eligibility flag, the exact
expiry instant, a negative unavailable group, Restore's loaded version, a same-id merge target), the service
(no Idempotency-Key to delivery-promise, a sweep past its limit, a redelivered fact re-applied, a merge saving only
the source, CheckoutCompleted failing on a closed cart, an equal price version replacing the price, a newer tax table
ignored), the router (no replay mark, a reused key replaying another request's answer, an answer exactly TTL old not
replayed, FINAL problems not stored) and the gateway (offer expiry kept in the answer's zone, a 4xx read as
unavailable): 24 killed. Equivalent, so not counted: "OUTCOME problems are not stored" (this catalogue declares no
OUTCOME problem) and "AbandonInactive lists carts an hour early" (the domain's own `ErrNotIdle` refuses them and the
policy skips that error).

## Findings

- `decodeJSON` (REST) and the A2A `decodeStrict` accepted a body with a stray closing bracket (`{}}`) because `dec.More()` is false before `}`/`]`; fixed in its own commit, seeds in the fuzz targets.
- Wave 2 (model-based tests for every aggregate, the service and the Idempotency-Key guard, replay, the gateway fuzz target): no defect that a pure fix could address; one contract question recorded as O3.

## Observations (behaviour kept; not changed by this PR)

- **O1 - `AcceptRequotedOffers` on a cart without a destination bricks the cart.** `Cart.AcceptRequotedOffers` does not require a destination, but `Restore` (`checkQuoteState`) rejects "a quote needs a destination". So `POST /carts/{id}/delivery-requote-acceptances` on a fresh cart answers 2xx and stores a quote; every later load of that cart fails with `invalid snapshot` (500 for GET and every command). Reproduced through the use cases on the in-memory store. Found by `TestPropCartMatchesModel` (`Restore(Snapshot())` is the identity after every step). The fix is an API contract decision (reject with `ErrNoDestination`, or relax the `Restore` invariant), so the model does not drive the command in that one state (marked O1 in the test); every other state is covered.
- **O2 - unmatched routes answer chi's plain text.** A path no route matches (for example an empty line segment, `PUT /carts/c/lines/`) gets chi's `404 page not found` as `text/plain`, not `application/problem+json`; unsupported methods likewise get a bodiless 405. `FuzzRoutes` allows exactly those two answers and requires JSON everywhere else.
- **O3 - a delivery-promise answer that breaks a cart quote rule is a stored 422 for 24 hours.** `QuoteDelivery` validates the mapped answer with the domain (`DeliveryQuote.validate`), which returns `shared.ErrValidation`; the catalogue maps that to `validation-failed` 422 with class FINAL ("every raise is a value-object rule on the request's own fields"). Here the cause is the upstream answer, not the request: an unknown tier, a repeated offer id, or an item that delivery-promise lists in two shipment groups (`toQuote` then puts its line in both groups) answer 422 and the Idempotency-Key replays that 422 for the TTL, even after delivery-promise answers correctly. Reproduced through the router over the memory store (an offer with tier `WARP`, then the same key: replayed 422). Whether such an answer should be a 503 `delivery-promise-unavailable` (RETRYABLE) or keep its 422 is a contract decision, so it is recorded, not changed.
- Kafka consumers: with never-failing fakes every outcome of `HandleMessage` is `nil` or the poison classification (`errPoison`); no retryable error is allowed by the oracle (none found).
- The MCP server and the A2A agent expose reads only (ADR 0009), so their fuzz targets assert the 4xx/not-found classes and never `internal-error`.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
