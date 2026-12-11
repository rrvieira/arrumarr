# Arrumarr

Arrumarr keeps a [Plex](https://www.plex.tv/) library tidy, through [Radarr](https://radarr.video/) and [Sonarr](https://sonarr.tv/), for the people who live in the house:

- **It unmonitors what the household watches.** Within the hour after someone in the house finishes a movie or an episode, Arrumarr unmonitors it in Radarr or Sonarr, so it is neither upgraded nor downloaded again. An episode is unmonitored alone: its season, its series and the episodes still to come are left as they are.
- **It suggests deleting what was watched long ago.** A movie, or a season that is over, that someone in the house watched whole, and that nobody watched any of for 90 days, is suggested for deletion. You decide each on its web page: delete it, postpone it, or keep it forever. It tells you on [Telegram](https://telegram.org/) when there are new suggestions, at most once a month.

Nothing is ever deleted without you choosing it, and Arrumarr never deletes a file itself: it asks Radarr or Sonarr to.

## How it works

**Who counts.** The household is the [Plex Home](https://support.plex.tv/articles/203815766-what-is-plex-home/) of the server's owner, as plex.tv tells: whoever joins or leaves it counts or stops counting, with nothing to set. Plays of other accounts, like friends the library is shared with, are ignored.

**What counts as watched.** Plex's history: a play counts once it went past the watched threshold set in Plex (90% by default). Marking an item watched or unwatched by hand changes nothing, since Plex doesn't record it there. A season counts as watched by someone once they watched all of its episodes; an episode never downloaded can't be, so its season is never suggested.

**Matching.** Movies are matched by their TMDB ID, and episodes by their file: Plex and Sonarr don't always agree on the titles or the numbers of episodes, but they see the same files. Plex, Radarr and Sonarr must see them at the same paths.

**Unmonitoring.** Arrumarr reads Plex's history every hour (as often as you set, and when you press **Scan now**), each play once and in order, and remembers how far it went: the plays made while it was stopped are handled when it starts again. On its first start, it starts at the end of the history: what was watched before unmonitors nothing. It never monitors anything: monitoring again is yours to do, in Radarr or Sonarr, and holds until the next play. If Radarr or Sonarr can't be reached, it waits and tries again, skipping nothing, and warns you on Telegram once it has failed for a day.

**Suggestions.** The library is scanned every hour, and an item is suggested when all of these hold:

1. It has files on disk.
2. For a season: it is not the specials, and it is over: all of its episodes aired, and the series ended or has a later season. The last season of a running series never is.
3. Someone in the household watched it whole.
4. Nobody in the household watched any of it for more than 90 days.
5. It isn't kept forever, nor, for a season, its series.
6. It wasn't postponed in the last 90 days.

Each suggestion shows who watched it and when, how much of it the others watched, and what deleting it frees. Biggest first.

**Deleting.** What you choose to delete is queued, and deleted one item at a time. When its turn comes, Arrumarr checks it still meets the conditions above and nobody is playing it, or leaves it alone and tells you why. When Radarr or Sonarr fail for a passing reason, as Sonarr answering "database is locked" while busy, the request is tried again within a minute, and then the item goes to the end of the queue, twice at most, before it fails.

- A movie is removed from Radarr, files and all. It isn't excluded from being added again.
- A season's episodes are unmonitored in Sonarr, then their files are deleted. The season and the series stay monitored as they were, so episodes added later, to this season or others, are downloaded as before. To get the season back, monitor its episodes again.

**Empty series.** A series that ended, has nothing on disk (specials included) and no episode monitored, as once its seasons were watched and deleted, is listed apart: Sonarr has nothing left to do with it. You can remove it from Sonarr, folder and all, through the same queue, which checks it is still empty when its turn comes. A series just added isn't one: its episodes are monitored while Sonarr looks for them.

Deleting is for good, unless Radarr or Sonarr have a recycling bin set (Settings → Media Management): the files then go there, and their space is only freed once the bin is emptied.

**Free space.** The page shows the free space of the disks that hold the library, as Radarr and Sonarr see them through their root folders, and what deleting all the suggestions would leave. It is read with each scan, and a minute after deletions, once the file system freed their space. When it falls below 1 TB (or as you set), the page shows it, and a Telegram message warns you once, with what the suggestions would free; it warns again only after there was enough free space in between. Root folders of Radarr and Sonarr on the same disk count it once.

**Notifications.** A Telegram message tells how many suggestions wait, how many are new, and what deleting them would free, in movies and in TV, and the free space, with a link to the page. It is only sent when some are new since the last one, and at most every 30 days. There are no reminders.

> [!IMPORTANT]
> The web page has no authentication: it is meant for your local network. To reach it away from home, connect through a VPN rather than exposing it to the internet.

## Getting started

### What you need

- Plex Media Server, Radarr and Sonarr, seeing the media at the same paths.
- The Plex account that owns the server, to sign in with: it reads the server's history and asks plex.tv who lives in the Plex Home. **Sign in with Plex**, on the settings page, gives Arrumarr a token of its own, which plex.tv lists among the account's devices as Arrumarr, to revoke apart from other apps.
- Radarr's and Sonarr's API keys, in their Settings → General.
- Optionally, a Telegram bot: [@BotFather](https://t.me/BotFather) creates it and gives you its token.

### Docker Compose

```yaml
services:
  arrumarr:
    image: rrvieir4/arrumarr:latest
    container_name: arrumarr
    restart: unless-stopped
    user: "1000:1000"
    ports:
      - "7880:7880"
    environment:
      - TZ=Europe/Lisbon
    volumes:
      - ./arrumarr:/data
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
```

The `./arrumarr` folder must exist and be writable by the `user` set, which owns the database. Then open `http://<host>:7880/settings`: enter Plex's address and **Sign in with Plex**, enter the addresses and API keys of Radarr and Sonarr, test each connection, and save. Plex's test checks that the account owns the server, and lists the household it found. Set Telegram up there too, with **Send a test message**.

Arrumarr does nothing until Plex, Radarr and Sonarr are set up.

### Configuration

Everything is set on the web page and kept in the database: the connections, and the periods and limits of the rules:

| Setting                           | Default    | What                                                        |
| --------------------------------- | ---------- | ----------------------------------------------------------- |
| Read Plex's history every         | 60 minutes | How soon what was watched is unmonitored, at most.          |
| Suggest after                     | 90 days    | How long an item goes without plays before it is suggested. |
| Postpone for                      | 90 days    | How long a postponed suggestion stays off the list.         |
| Free space is low below           | 1 TB       | When the page shows it, and you are warned, once. 0: never. |
| Tell of suggestions at most every | 30 days    | The least time between two notifications.                   |
| Warn when unmonitoring fails for  | 1 day      | How long unmonitoring fails before you are warned, once.    |

Only how Arrumarr runs is set with environment variables:

| Variable        | Default       | What                                                     |
| --------------- | ------------- | -------------------------------------------------------- |
| `TZ`            | UTC           | The time zone of the times in the messages.              |
| `DATABASE_PATH` | `arrumarr.db` | The SQLite database. The image sets `/data/arrumarr.db`. |
| `LOG_LEVEL`     | `info`        | `debug`, `info`, `warn` or `error`.                      |

## Development

It needs Go and Node. `make` lists the tasks:

```console
make run      # build and run at http://localhost:7880, configured by .env (see .env.example)
make dev      # the same, with a live-reloading UI at http://localhost:5173
make check    # the Go tests, go vet, gofmt, golangci-lint, and the UI's type check and lint
make image    # the Docker image, into the local Docker
```

## License

[MIT](LICENSE)
