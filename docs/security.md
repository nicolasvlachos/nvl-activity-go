# Security

## Permissions

Your `Authorizer` decides on every operation, and any error stops it. Return `activity.ErrForbidden` to deny. Take the actor from your authentication, never from a request body. Only trusted background code should use `activity.System`.

`List` can read across all subjects, so allow `ListAction` only for administrators, or check `Target.Filter`.

When `ReadRestrictedAction` is denied, `Timeline` and `List` leave restricted entries out. Stored events that are no longer in the catalog count as restricted.

## Sensitive values

- Only declared fields are stored. Undeclared fields are an error.
- Redacted values are never encoded, stored, hashed or put in an error.
- Capturing an encrypted column requires redaction, because it would otherwise be stored as plain text. Encrypting the same value again after a key rotation is not recorded as a change.
- `SubjectID`, actor IDs and unredacted values are stored as given. Do not use an email address as an ID.

## Showing entries

- `present` returns plain text, not HTML. Names and values come from users, so escape them, as `html/template` and most frontend frameworks do. Control characters are removed.
- Links come from your `Names` functions as they are.
- A `Names` function should leave out records the reader may not see. The presenter does not ask your `Authorizer`.

## What capture does not see

| Write | What to do |
|---|---|
| Updates and deletes on a query, `Upsert`, `InsertMany`, raw SQL | Call `Record` in the same transaction |
| `Attach`, `Detach`, `Sync`, `Toggle` and other changes to a join table | Same |
| Cascading deletes and triggers in the database | Same, or delete the related models in Go |
| Writes with `event.Muted` | Same |
| Writes with a context that carries a connection but no application | Same, or use the application's context |
| Writes through another Go type for the same table | Capture that type too |
| Old values from `model.Update` and `model.Delete` | They come from the struct you pass and can be stale, or empty if you only set its ID. For updates use `model.Save`, which locks and rereads the row. For deletes use `model.Destroy`, or load the row with a lock first |
| A second attempt with the same struct after a rollback | A rollback does not reset the struct, so Laravel may see nothing to change: the write or its entry can be missing. Load models inside the transaction, so that every attempt starts from the stored row |
| A new value for a model's own ID | Later entries have the new ID, and earlier ones keep the old one |

If you capture a user's password column, an `Actor` function that refuses guests also refuses the login: Laravel may store a new password hash before the user is signed in. Return a system actor there.

## Changing history

The package cannot edit an entry, but anyone with SQL access can. For stronger protection, give the application's database role only `SELECT`, `INSERT` and `DELETE` on `nvl_activity_entries`, plus `UPDATE (id)`, and run migrations with another role. PostgreSQL requires an `UPDATE` privilege for the row locks that purging takes.
