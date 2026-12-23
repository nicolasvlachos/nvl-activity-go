# API

## Events

Every entry belongs to an event in the catalog, which is checked when the service is built.

| Field | Meaning |
|---|---|
| `Name` | Lowercase letters, digits, `_` and `.`, up to 100 characters |
| `SubjectTypes` or `NoSubject` | Which records the event is about. Set exactly one |
| `AllowSystem` | Lets actors made with `activity.System` record it |
| `ChangeFields`, `ContextFields` | The only fields an entry may contain |
| `Redact` | Declared fields whose values are replaced with `"[redacted]"` |
| `Retention` | `activity.KeepFor(duration)` or `activity.Forever()`. Required |
| `Restricted` | Reading it also needs `ReadRestrictedAction` |

## Subjects and actors

Both are a type and an ID, so one log covers every kind of record. The same ID under two types never mixes. An event can allow several subject types, and a type can be both a subject and an actor, such as a user who edits another user.

Types are part of the stored history. Choose short, stable names such as `order` and keep them when you rename the Go type. IDs are text up to 191 characters, so numbers, UUIDs and codes all work.

## Recording

`Record` returns the stored entry. To make a retry safe, set `ID` and `OccurredAt` yourself, for example in the queue job's payload. The same ID and content returns the first entry. Different content returns `ErrConflict`. Two retries that differ only in a redacted value count as the same, unless one of the values is nil: nil is stored as `null`, even in a redacted field. After an entry is purged, its ID can be used again.

`Old` and `New` accept any value that encodes as JSON. Changes and context may each be 64 KiB and nest 8 levels deep. Times are kept in UTC to the microsecond. Numbers are written without exponents, so `1e3` is stored as `1000`.

### From models

`laravelactivity.CaptureModel` records the writes of one model. The subject's ID is the model's `id` unless you set `SubjectID`.

- `laravelactivity.WithBatch(ctx, activity.NewBatchID())` groups everything captured in one request or import. Read it back with `ListFilter.BatchID`.
- `Context` in `ModelOptions` adds values to each entry, such as the request ID. Declare them in the event's `ContextFields`.

## Reading

`Timeline` returns one subject's entries and `List` filters across subjects, both newest first. Pass `Page.Next` as the next `PageInput.Cursor`, with the same filter. A page holds up to 100 entries, 50 by default. There is no total count.

These reads are for browsing. An entry that commits late, or has an older `OccurredAt`, can appear behind a cursor you have already passed, so do not use them as a change feed.

`Find` returns `ErrNotFound` both for a missing entry and for one the actor may not read.

## Text for people

`present.New` checks its configuration at startup. Make one presenter for each language and share it between requests.

- `List` names the subject: "Alice changed the price of Desk lamp from €49.00 to €59.00".
- `Timeline` is for the subject's own page and leaves it out: "Alice changed the price from €49.00 to €59.00".

Without configuration, events ending in `.created`, `.updated`, `.deleted` and `.restored` get a sentence like these, and others read "Order shipped by Alice". So do events without a subject: "Report created by Alice". Field names become words, so `unitPrice` is "unit price".

| Config | Use |
|---|---|
| `Sentences` | Your own sentence for an event: `"{actor} shipped {subject}[ with {carrier}]"`. Text in brackets is left out when a value inside it is missing |
| `Fields` | A label, a format, or the type of record whose ID the field holds. Formats: `Money`, `Choice`, `Time` or your own function |
| `Names` | One function for each type, from IDs to names and optional links. Each is called at most once per page |
| `Types` | The word for a type, used when a record has no name and in "this order" |
| `Phrases` | All built-in wording, for another language. Start from `present.English()` |

An item encodes as JSON like this. The `parts` add up to `text`, so a frontend can style or link them.

```json
{
  "id": "0195…", "event": "order.updated", "at": "2026-12-22T13:00:00Z",
  "text": "Alice changed the price from €49.00 to €59.00",
  "parts": [{"kind": "actor", "text": "Alice"}, {"text": " changed the "}, {"kind": "field", "text": "price"}, …],
  "actor": {"type": "user", "id": "1", "label": "Alice", "url": "/users/1"},
  "subject": {"type": "order", "id": "42", "label": "Order 42"},
  "changes": [{"field": "price", "label": "price", "old": "€49.00", "new": "€59.00"}],
  "details": []
}
```

`details` holds the context fields. A blank `old`, `new` or `value` means nothing was stored. A redacted value is blank too, with `"hidden": true`. Long values are cut to 80 characters, except those from your own `Format`. Names are the current ones, not those at the time of the entry. A record without a name shows as its type and ID, such as "user 7".

Once a record is deleted, its name can no longer be looked up. To keep it, record the name and use it in the sentence: `"order.deleted": "{actor} deleted {name}"` shows the name the record had.

`Money` always shows two decimals and commas between thousands. For other currencies or number styles, pass your own `Format`.

## Errors

Match with `errors.Is`. The package's own messages say what is allowed and never repeat the values you passed.

| Error | Meaning |
|---|---|
| `ErrInvalid` | Wrong configuration or input |
| `ErrForbidden` | Your authorizer denied the action |
| `ErrNotFound` | No such entry, or not visible to the actor |
| `ErrConflict` | The ID was already used for different content |
| `ErrRetryTransaction` | Roll back and run the whole transaction again, loading its models again too |
