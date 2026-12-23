# Studio

A small Laravel Go application that uses nvl-activity-go and nvl-media together, behind HTTPS in Laravel Herd. It is based on the media package's starter app and is for local use only.

It edits one product and shows its activity. You can sign in as `editor` or as `viewer`, who may only look.

## Run it

You need macOS with Herd, Go 1.27+, and PostgreSQL's `initdb` and `pg_ctl` on your `PATH`.

```sh
./studio.sh up        # start, then open https://nvl-activity.test
./studio.sh password  # show the generated password
./studio.sh run nvl:activity:doctor
./studio.sh down      # stop and remove the Herd site; data is kept
./studio.sh reset     # also delete the database, uploads and password
```

`up` starts a private PostgreSQL, the web server, a queue worker and the scheduler. Everything it creates is in `.studio`, which Git ignores. Uploads are not scanned for viruses unless `CLAMD_ADDRESS` is set.

## What it shows

| Try this | What happens |
|---|---|
| Save the product as `editor` | The change is recorded in the same transaction. The timeline says what changed, and that the private note did, but not its text |
| Save it as `viewer` | The activity rules refuse the entry, so the change is undone. A real app should check permission first |
| Upload an image | The file and its entry are saved together, through media's `BeforeCommit` |
| Choose a cover | The media attachment, the product and the entry are saved together or not at all |
| Announce | A queue worker publishes the product as a system actor. Running the job twice records it once |

Save the product before uploading, because each file is recorded on the product.

## Tests

```sh
NVL_TEST_POSTGRES_DSN=postgres://... go test -race ./...
```

`make check` does not include these tests.
