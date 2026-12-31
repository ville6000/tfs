# tfs

A fast terminal client for **on-premises Azure DevOps Server** (formerly TFS).

Browse and update work items, explore the backlog hierarchy, list and check out pull requests,
and spin up git worktrees straight from a work item — with interactive terminal UIs built on
[Bubble Tea](https://github.com/charmbracelet/bubbletea), and plain/JSON output for scripts.

```
 tfs  Demo
  ID  TYPE        STATE   ASSIGNED     TITLE
▌ 6   Bug         New     Alice Smith  Login button misaligned on Safari
  4   Task        Active  Alice Smith  [API] Add reset endpoint
  3   User Story  New     —            As a user I can reset my password
  2   Feature     Active  Bob Jones    Login and accounts
3/4
enter details • o open in browser • s set state • a assign to me • w worktree • c comment • …
```

## Features

- **Home screen** — `tfs` on its own shows what waits for you: pull requests to review, including
  those assigned to a group or team you belong to, and release approvals; and how your own pull
  requests, builds and user stories are doing.
- **Activity** — what you did on a day or over a few days: the work items you changed and how
  (created, Active → Resolved, commented, …), your pull requests created or closed, and your builds.
- **Working hours** — log, search, change and remove your time in 7pace Timetracker, by type of
  work, on servers that have it.
- **Work items** — list, filter, show (description, repro steps, acceptance criteria, comments
  rendered as Markdown), create, update state/title/assignee/description/acceptance criteria/repro
  steps, comment, open in the browser.
- **Hierarchy tree** — Epic → Feature → Story → Task in backlog order with assignees, collapsible;
  reorder items and the new order is saved to the server. Ancestors of matches stay visible so the
  tree stays connected.
- **Backlog progress** — epics and features with how many of their features and stories are done,
  e.g. an epic with 2/5 features done.
- **Pull requests** — list with approval status, view details, reviewers and comment threads
  (replies nested under the comment they answer, resolved threads collapsed, @-mentions shown by
  name), open, check out the source branch or create a worktree for review, approve, set
  auto-complete (with the merge type the branch's policies allow), and create a PR for the current
  branch — on the server (pushing the branch and linking its work item) or via the create-PR page.
- **Builds** — recent runs of your build pipelines (classic and YAML) with live status, each
  build's stages, jobs and tasks with their errors, and task logs.
- **Releases** — a dashboard of your classic release pipelines showing what is deployed on each
  stage, release history, the work items a release brings to a stage, and approving or rejecting
  pending approvals.
- **Branches and worktrees** — `tfs wi branch 123` creates a branch named after the work item
  from the latest default branch and switches to it; `tfs wi worktree 123` puts it in a git
  worktree next to your repository instead.
- **Interactive when it helps, scriptable when you need it** — TUIs in a terminal; static tables
  when piped or with `--no-tui`; `--json` everywhere.
- **Per-repository config** layered over your global config.

Supports Azure DevOps Server 2019 and later (set `apiVersion` to `5.0` for 2019).

## Install

```bash
brew install ville6000/tap/tfs
```

Or with Go 1.26+:

```bash
go install github.com/ville6000/tfs/cmd/tfs@latest
```

Or download a binary for macOS, Linux or Windows from the
[releases page](https://github.com/ville6000/tfs/releases).

## Quick start

```bash
tfs config wizard                 # collection URL, default project, …
tfs auth login                    # store the personal access token in the macOS Keychain
tfs                               # home screen: what waits for you
tfs wi list                       # interactive list of open work items
```

### Personal access token

`tfs` authenticates with a personal access token. On macOS, store it in the Keychain:

```bash
tfs auth login                    # prompts for the token (hidden)
bw get notes TFS_PAT | tfs auth login   # or pipe it in, e.g. from a password manager
tfs auth status                   # where the token comes from; never prints it
tfs auth logout
```

`tfs auth login` checks the token against the server of the global `collectionUrl` (or
`--url`) and stores it for that server only (`scheme://host[:port]`). Pointing `collectionUrl`
at another server — from a project config or `TFS_COLLECTION_URL` — finds no token, so the
token is never sent anywhere else, and `tfs` refuses redirects to other servers.

The Keychain item trusts only the `tfs` binary that stored it, so tools that run as you, such
as `security find-generic-password` or a coding agent, can use the token only through `tfs`,
not read it. After upgrading `tfs`, macOS asks once whether the new binary may use the item.
The Homebrew cask signs `tfs` with the hardened runtime, which stops other programs from
injecting code into it or attaching a debugger to read the token.

Elsewhere, or in CI, set the **`TFS_PAT`** environment variable; it takes precedence over the
Keychain. `TFS_PAT` is not bound to a server, so `tfs` refuses to send it to one that only the
repository's project config names: set that server in your global config (`tfs config set
collectionUrl <url> --global`) or in `TFS_COLLECTION_URL`.

The token is never written to the config files. Create a token with **Custom defined** scopes
and grant only what you use:

| Scope                      | Needed for                                                |
|----------------------------|-----------------------------------------------------------|
| Work Items — Read & write  | `wi …`, `board open` (Read is enough for list/show/tree/progress) |
| Identity — Read            | finding pull requests assigned to your groups on the home screen |
| Code — Read                | `pr …`                                                    |
| Code — Read & write        | `pr create --submit`, `pr approve`, `pr autocomplete`, `n` `a` `A` `m` in the PR views |
| Code — Read & write, Work Items — Read | linking the branch's work item to a new PR (`pr create --submit`, `n`) |
| Build — Read               | `build …`                                                 |
| Release — Read             | `release` dashboard, history, `release show`, `release approvals` |
| Build — Read, Work Items — Read | the work items of a release (`release show`)        |
| Release — Read, write, execute & manage | `release approve`, `release reject`             |
| Work Items — Read, Code — Read, Build — Read | `activity` (a section the token lacks the scope for shows the error) |

`pr checkout`, `pr create --submit` and `wi worktree` run your local `git`, which uses your normal git credentials.
Inside the interactive views `git` cannot ask for a password or passphrase, so pushing from the
PR list (`n`) needs a credential helper or an ssh agent.

The token is sent with HTTP Basic auth, so `tfs` refuses plain `http://` collection URLs. For a
local test server set `TFS_ALLOW_INSECURE=1`.

### 7pace login

7pace Timetracker does not accept the personal access token. `tfs worklog` signs in to it with
your Windows account instead (NTLM), which on macOS is stored in the Keychain too:

```bash
tfs auth login --7pace                          # prompts for the user and password (hidden)
tfs auth login --7pace --user 'DOMAIN\name'     # the password can be piped in, like the token
tfs auth logout --7pace
```

The login is checked once before it is stored, for that 7pace server only, and `tfs` never tries a
rejected password again by itself: repeated wrong passwords can lock a Windows account. When your
password changes, store it again. Elsewhere, or in CI, set `TFS_7PACE_USER` and
`TFS_7PACE_PASSWORD`, which take precedence over the Keychain.

## Commands

Run `tfs <command> --help` for every flag.

### Home

```bash
tfs                                          # in a terminal, once a server is configured
tfs home                                     # the same, anywhere
tfs home --no-tui                            # static output; --json for scripts
```

The home screen lists, for the project:

- **Waiting for your review** — active pull requests where you, or a group or team you belong to
  (also through other groups), are a reviewer that has not voted yet. Drafts and your own pull
  requests are left out, and so is a group request once a teammate has voted for the group. The
  `FOR` column says whether the review was asked of you or of one of your groups.
- **Your pull requests** with their approval status. One that cannot merge into its target until
  you resolve conflicts is marked `[conflicts]`, in red.
- **Your user stories** — open user stories assigned to you (Product Backlog Items in Scrum,
  Requirements in CMMI); features, epics, tasks and bugs are left out.
- **Release approvals** waiting for you or your groups (limited by `releasePipelines`).
- **Your builds** — your newest build of each pipeline and branch from the last 7 days. While one
  is running the section refreshes every 10 seconds.

Move between sections with `tab` / `shift+tab`; the keys of the list each row comes from work
there too, e.g. `c` checks out a pull request, `a` approves a pull request waiting for your review
or a release, `m` sets your pull request to auto-complete and `s` sets a work item's state. Finding reviews requested from your groups reads your group memberships, which needs
the Identity "Read" scope; without it, the screen says so and shows the reviews requested from
you only. A section the token lacks the scope for shows the error and the rest still load.

### Activity

```bash
tfs activity                                 # what you did today
tfs activity yesterday
tfs activity 2026-12-10
tfs activity --since 2026-12-07 --until 2026-12-11
tfs activity --since 2026-12-01 --json       # --until defaults to today
```

Lists what you did in the project, in your local time zone, in a section for each kind with
its count:

- **Work items** you changed, with what you did to each: `created`, a state change such as
  `Active → Resolved`, `assigned to …`, `commented`, or `edited` for any other change. Links that
  tools add for you (to a commit, branch, pull request, build or deployment) do not count.
- **Pull requests** of yours that were created, completed or abandoned.
- **Builds** you queued.

`enter` opens the work item, pull request or build, `o` opens it in the browser and `tab` moves
to the next section.
Reviews you voted on and commits are not included. tfs reads the history of the 200 work items
you changed that changed most recently, and your newest 200 pull requests, and says when that
may have left something out.

### Working hours

```bash
tfs worklog                                  # this week's worklogs, to search and change
tfs worklog add 1234 1h30m -t development -m "Status page"
tfs worklog add 0:45 -t code-review          # on the work item in the branch name
tfs worklog add 1234 30m -t meeting --date yesterday --at 09:30
tfs worklog list                             # what you logged today, with the total
tfs worklog list --since 2026-12-07 --until 2026-12-11
tfs worklog types                            # the types your server has
tfs worklog delete <worklog-id>              # asks first; --yes to skip
```

Logs your hours in [7pace Timetracker](https://www.7pace.com), on servers that have it; see
[7pace login](#7pace-login). `tfs auth login` and `tfs config wizard --global` check whether your
server does and save the answer as `sevenPaceUrl`. Until an address is saved there, the command,
its keys and its settings are not shown anywhere.

A length is like `45m`, `1h30m`, `1.5h` or `1:30`. Time logged for today ended just now, and time
logged for another day started at 12:00, unless `--at` says when it started. In a terminal, leave
out `--type` to pick one from a list.

When the server does not answer, the time may have been logged anyway. `tfs` does not try again;
look at `tfs worklog list` first.

`tfs worklog` on its own opens your worklogs in a terminal, and prints today's elsewhere. `T` on
the home screen opens them too, and `t` on a work item in any list, the tree or its details logs
time on it.

| Key           | Action                                                                        |
|---------------|-------------------------------------------------------------------------------|
| `/`           | search by work item number, title and description; the best match comes first |
| `f`           | timeframe: today, yesterday, or this or last week, month or year              |
| `p`           | show one project                                                              |
| `n`           | log time, step by step; the first step is a list of work items to search      |
| `d`           | duplicate: log time like the selected worklog, for today unless you change it |
| `e`, `enter`  | change the length, type and description                                       |
| `x`           | delete, after asking                                                          |
| `m` / `M`     | default type of the selected work item / of the collection                    |
| `r`           | read the worklogs and the types again                                         |

Letters may be left out of a search, so `stpg` finds "Status page"; with several words, all of them
must match.

**Logging time.** `n` lists the work items you logged time on in the timeframes you have looked at,
the latest first, and then the other open ones assigned to you, in every project of the collection.
Type a number or a part of the title to search them. When none matches, or none has the number you
typed, `enter` searches the whole collection, and `ctrl+f` does so at any time. The type, the
length, the description and the start follow, one step at a time: `enter` goes on, `esc` goes back,
and `ctrl+s` saves from any step once there is a length. `t` on a work item starts at the type.

**Default types.** The form and the type picker start at the work item's default type, or else at
the collection's, and `tfs worklog add` uses it when there is no terminal to ask in. Set them with
`m` and `M`, in `tfs config wizard --global`, or with:

```bash
tfs config set defaultWorklogType Development
tfs config set worklogItemTypes "1234=Meeting, 5678=Support"
```

**Cache.** The list opens with what it showed last time and reads it again in the background. A
worklog is always read from 7pace before it is changed or deleted. Your worklogs since the start of
last year, the titles of their work items and the worklog types are kept in a `tfs/worklogs-….json`
file for each 7pace server and collection, next to the [user names](#pull-requests).
`tfs auth logout --7pace` deletes it.

### Work items

```bash
tfs wi list                                  # open items in the default project
tfs wi list -t bug -s active -a @me          # filters; slugs work: -t user-story -s in-progress
tfs wi list --tag backend --resolved         # --all / --open / --resolved shorthands
tfs wi tree                                  # whole project hierarchy
tfs wi tree 1234                             # an item, its ancestors and everything below it
tfs wi tree -T task -S removed               # deny-lists: --no-type / --no-state
tfs wi tree --board "Team A"                 # only items on a team's board (--team works too)
tfs wi progress                              # epics and features with how many children are done
tfs wi progress --board "Team A" --all       # a team's board, finished epics and features too
tfs wi show 1234                             # details; omit the id to pick from a list
tfs wi open 1234
tfs wi create -t bug --title "Login fails" --parent 1200 -a @me
tfs wi create --parent 1200 --title "Sign in with SSO"   # type follows the parent: Epic → Feature → Story → Task
tfs wi create -t user-story --title "SSO" --acceptance-criteria "Users can sign in with SSO"
tfs wi create                                # interactive form
tfs wi update 1234 --state active --assigned-to @me
tfs wi update 1234 -d "Needs a migration"   # replace the description (-d "" clears)
tfs wi update 1234 -d - < notes.txt          # read the description from stdin
tfs wi update 1234 --acceptance-criteria "Users can sign in with SSO"   # '-' reads stdin, "" clears
tfs wi update 1234 --repro-steps - < steps.txt   # a Bug's repro steps, which its web form shows
tfs wi comment 1234 "Retested on staging"
tfs wi comment 1234 - < notes.txt           # read the comment from stdin
tfs wi branch 1234                           # new branch feature/1234-<slug> from origin's default branch
tfs wi branch 1234 --from-current            # ...or from the branch you are on
tfs wi worktree 1234                         # the same branch, in a worktree at ../1234-<slug>
```

Descriptions, acceptance criteria, repro steps and comments are plain text: line breaks and
indentation are kept, and Markdown is not converted, so `##` or `- item` show up as typed. On a
Bug, the web form shows Repro Steps rather than Description, so use `--repro-steps` there; tfs
warns when you set only the description of a Bug.

In the tree, press `i` on an item to create a child under it. The type is preselected from your
process (Epic → Feature → User Story / Product Backlog Item / Requirement → Task), and the new
item appears in place.

The project tree lists siblings in backlog order, like the web backlog. Press `K`/`J` (or
`shift+↑`/`shift+↓`) to move an item up or down among its siblings; the new order is saved to
the server, so it shows on the web backlog too. Reordering uses the backlog of the team given
with `--team`, the configured `team`, or else the project's default team, and needs Azure
DevOps Server 2020 or later. Items hidden by filters (closed items, by default) are skipped
when moving. In `wi tree <id>`, only the items below that item can be moved.

`wi list` and `wi tree` take `--team <name>` (alias `--board`) to show only the items on that
team's board, i.e. under the team's area paths. Parents from other areas stay in the tree,
dimmed. Set `team` in the config to make that the default, and pass `--team=` to see the
whole project again.

By default lists and trees hide `Closed` and `Removed` items (`--all` shows them); trees also hide
Test Cases, Plans and Suites unless you ask for them with `--type`.

`wi progress` shows the project's epics and features as a tree, each with a bar and a count of
its children that are done, like the web backlog's "Progress by Features" and "Progress by User
Stories" rollups:

```
#12 Epic [Active] Login and accounts            ████░░░░░░ 2/5 features · Alice Smith
├── #20 Feature [Active] Sign in with SSO       ████░░░░░░ 3/7 stories
└── #21 Feature [New] Password reset            no stories
```

An epic counts its features and a feature its user stories (Product Backlog Items in Scrum,
Requirements in CMMI; in Basic, which has no features, an epic counts its issues). A child is
done when its state is in the Completed category of your process, such as `Closed` or `Done`;
`Removed` children are not counted. Finished epics and features are hidden but still counted
in their parent's progress; `--all` shows them. With `--team` (or the configured `team`), only the
epics and features on that team's board are listed, and all their children are counted wherever
they are. The view has the tree's keys; press `r` to refresh the counts after changing a state.
`--json` adds a `progress` object (`done`, `total`, `unit`) to each epic and feature.

**Slugs**: type and state filters accept slugs — the name lower-cased with spaces replaced by
hyphens — so `-t user-story` means `User Story` and `-s to-do` means `To Do`.

### Pull requests

```bash
tfs pr list                                  # active PRs in the project
tfs pr list --status all --creator alice --repo web
tfs pr show 4567
tfs pr show 4567 --comments                  # include comment threads (--json keeps system/deleted ones)
tfs pr open 4567
tfs pr checkout 4567                         # fetch and switch to the source branch, up to date
tfs pr checkout 4567 --worktree              # or a worktree at ../<repo>-pr-4567, up to date
tfs pr create                                # open the create-PR page for the current branch
tfs pr create --target develop
tfs pr create --submit                       # create it: push, title from branch, link work item
tfs pr create --submit --draft --title "Add reset endpoint" --description "Details"
tfs pr create --submit --fill-commits        # the branch's commits as the description
tfs pr create --submit --editor              # write title and description in your editor, from the template
tfs pr create --submit --work-item 123 --work-item '#124'
tfs pr approve 4567                          # vote approve, as yourself
tfs pr approve 4567 --auto-complete          # and complete it once its policies pass
tfs pr autocomplete 4567 --merge-strategy squash --delete-source-branch --complete-work-items
tfs pr autocomplete 4567 --off
```

`pr list` and `pr show`, like the home screen, mark an active pull request that cannot merge until
its author resolves conflicts with `[conflicts]`, in red.

`pr checkout`, with or without `--worktree`, fast-forwards a local copy of the source branch that
is behind the pull request's; one with commits of its own is left as it is, and tfs says so.

`pr create --submit` pushes the branch first when the remote lacks it or is behind (never forced;
`--no-push` skips this). When the remote branch has commits yours lacks, it is left alone with a
warning, and the pull request shows the remote's commits until you pull and push. It links the
work item whose id is in the branch name, per `branchTemplate`. The title comes from the branch
name without its prefix (`feature/42-add-reset-endpoint` → `Add reset endpoint`). The
description is empty unless given; `--fill-commits` adds the branch's commits that are not on
the target branch as a Markdown list, cut short to fit the server's 4000-character limit.
`--editor` (`-e`) opens the title (first line) and description in git's editor (`GIT_EDITOR`,
`core.editor`, `VISUAL`, `EDITOR`) before creating it; without `--description` the description
starts from the repository's pull request template, found where Azure Repos looks
(`pull_request_template.md` or `.txt` in `.azuredevops`, `.vsts`, `docs` or the root, or a
target-branch one in `pull_request_template/branches/`), read from your working tree. Save an
empty file to cancel; when creating fails, tfs says where the text you wrote is kept. In the
interactive `pr list`, press `n` to create a pull request for the current branch from a form
with the same defaults; it offers to add the branch's commits to the description.

`pr approve` votes approve as you, adding you as an optional reviewer when you are not one, as
the web UI does. `pr autocomplete` sets the pull request to complete by itself once its required
reviewers have approved and its other policies pass; `--auto-complete` on `pr approve` does both.
The merge options start from what the pull request already has, changed by the flags given. The
merge strategy (`merge`, `squash`, `rebase` or `semilinear`) must be one the target branch's
"Limit merge types" policy allows, since auto-complete would otherwise get stuck; without
`--merge-strategy` the pull request's own is kept if allowed, else the first allowed one is used.
Both ask for confirmation unless `--yes` is given.

In the pull request list, a pull request's detail and the home screen, press `a` to approve, `A`
to approve and set auto-complete, and `m` to set auto-complete (or turn it off when it is on).
`A` and `m` open a form to pick the merge type, from those the policies allow, and whether to
delete the source branch and complete the linked work items. `pr show` and the detail say when
auto-complete is on, who set it and how it merges.

The interactive detail view always loads the comment threads; `--comments` adds them to
`--no-tui` and `--json` output. In JSON each thread carries its raw `status` and a `resolved`
flag, replies carry `parentId` (absent on top-level comments), and the description and comments
list the users they @-mention as `mentions: [{"guid", "displayName"}]` — each `guid` written
exactly as in the text's raw `@<guid>`, and `displayName` empty when the user is unknown. Names
are kept in `tfs/users.json` under the user cache directory (`$XDG_CACHE_HOME` or `~/.cache` on
Linux, `~/Library/Caches` on macOS, `%LocalAppData%` on Windows). Every command adds the users
its server responses show (assignees, authors, reviewers, approvers, …) and corrects names that
changed, so mentions usually resolve without a lookup. A cached name is checked again after 30
days, an id the server cannot resolve after a day, and users not seen for 180 days are dropped.

### Builds

Builds of classic and YAML pipelines.

```bash
tfs build                                    # recent builds
tfs build --pipeline frontend-ci --branch main
tfs build -b . --mine                        # your builds of the current git branch
tfs build --result failed
tfs build show 1234                          # stages, jobs and tasks with their errors
tfs build log 1234                           # logs of the failed tasks
tfs build log 1234 --task "npm test"
```

In a terminal, the build list and build view refresh every 10 seconds while builds are running.
In a build, the cursor starts on the first failed task: its errors show below the list, `f`
jumps to the next failure and `enter` opens the task's log at the end, where failures usually are.
Limit the list to your pipelines permanently with `tfs config set buildPipelines "frontend-ci, backend-ci"`.

### Releases

Classic release pipelines (Pipelines → Releases).

```bash
tfs release                                  # dashboard: newest release on every stage of each pipeline
tfs release --pipeline frontend              # one pipeline's release history
tfs release show 142                         # a release, its stages and the work items it brings
tfs release show 142 --stage Test            # … the work items it brings to Test
tfs release approvals                        # approvals waiting for you (including your groups')
tfs release approve 142 --stage Prod -m "Smoke tests green"
tfs release reject 142 --stage Prod -m "Blocked by incident"
```

The dashboard lists, for each stage, the newest release that reached it, so you can see what is
deployed where, e.g. `Dev ● Release-12  Test ✔ Release-11  Prod ⏸ Release-11`
(✔ succeeded, ● deploying, ⏸ awaiting approval, ✘ failed or rejected, ○ not started).

A release shows the work items that deploying it brings to a stage: for each build it deploys,
the work items of the builds since the one on that stage, i.e. since the last release deployed
there. The list follows the stage under the cursor and starts on the first stage awaiting
approval, so you see what you are approving. `tab` moves into the list; `enter` shows a work
item and `o` opens it. Artifacts other than builds (Git, GitHub, Jenkins, …) are not compared;
the list says so. When no earlier deployment to the stage is found, it lists the work items
associated with the release's own builds.

Limit it to the pipelines you work on with `--pipeline`, or permanently:

```bash
tfs config set releasePipelines "frontend, backend"
```

Approving and rejecting always ask for confirmation (the default answer is no) and record an
optional comment; in scripts pass `--yes`. In the confirmation, `ctrl+s` confirms straight from
the comment field and `esc` cancels. You can only approve stages you are an approver of.

`tfs` never starts or promotes a deployment by itself — releases move on through their
pipeline's own triggers and approvals.

### Boards

```bash
tfs board open
```

### Project resolution

Commands that need a project use, in order: `--project`, the `defaultProject` config, and
finally the project of the current repository's git remote (`…/{project}/_git/{repo}`).

## Interactive views

Lists, the tree, and detail views are interactive when stdin and stdout are a terminal.

| Key                                      | Action                                                                              |
|------------------------------------------|-------------------------------------------------------------------------------------|
| `↑`/`↓`, `j`/`k`, `g`/`G`, `pgup`/`pgdn` | move                                                                                |
| `/`                                      | filter (lists)                                                                      |
| `enter`                                  | details                                                                             |
| `i`                                      | new child of the selected work item (tree, details)                                 |
| `K`/`J`, `shift+↑`/`shift+↓`             | move up / down in the backlog (tree)                                                |
| `o`                                      | open in browser                                                                     |
| `y`                                      | copy URL to clipboard                                                               |
| `s`                                      | set state (work items)                                                              |
| `a`                                      | assign to me (work items)                                                           |
| `c`                                      | comment (work items) / checkout (PRs)                                               |
| `b`                                      | create and switch to the work item's branch (list, tree, details)                   |
| `w`                                      | create worktree                                                                     |
| `p`                                      | go to parent (work item details)                                                    |
| `a` / `x`                                | approve / reject a pending release approval (release, my approvals)                 |
| `ctrl+s` / `esc`                         | confirm / cancel (approve and reject confirmations)                                 |
| `t`                                      | log time (work items; see [Working hours](#working-hours))                          |
| `T`                                      | your worklogs (home)                                                                |
| `P`                                      | my pending approvals (release dashboard)                                            |
| `f`                                      | next failed task (build)                                                            |
| `tab`                                    | switch between stages and work items (release); next section (home)                 |
| `shift+tab`                              | previous section (home)                                                             |
| `←`/`→`, `space`, `e`, `z`               | collapse, expand, toggle, expand all, collapse all (tree)                           |
| `e`                                      | show / hide resolved comment threads (PR details)                                   |
| `r`                                      | refresh                                                                             |
| `esc`                                    | back                                                                                |
| `?`                                      | all keys                                                                            |
| `q`                                      | quit                                                                                |

Use `--no-tui` for static output or `--json` for machine-readable output. Colors are disabled
automatically when output is piped or `NO_COLOR` is set. Markdown styling follows
`GLAMOUR_STYLE` if set.

## Configuration

```bash
tfs config list                              # every key, its value, and where it came from
tfs config get defaultProject
tfs config set defaultProject Portal         # project file inside a repo, else global
tfs config set apiVersion 5.0 --global
tfs config unset branchTemplate
tfs config wizard                            # in a repo: asks whether to set up the repo or global
tfs config wizard --local                    # the current repository's project config
```

**Global config**: `$XDG_CONFIG_HOME/tfs/config.json` (when set to an absolute path) or
`~/.config/tfs/config.json`.

**Project config**: inside a git repository, `.config/tfs.json` or `.tfs.json` at the
repository root is merged over the global config field by field. Writes go there by default;
pass `--global` to write to the global file. Config files are written with mode `0600`.

Inside a repository, `tfs config wizard` first asks whether to configure the repository or the
global config, and preselects the repository once a global config exists. For the repository it
starts with empty fields that show the global values greyed out, and saves only what you fill
in, so the file holds just the overrides and can be committed for everyone on the project.

| Key                | Default               | Description                                                   |
|--------------------|-----------------------|---------------------------------------------------------------|
| `collectionUrl`    | —                     | e.g. `https://ado.example.com/DefaultCollection` (required)   |
| `defaultProject`   | —                     | project used when `--project` is omitted                      |
| `team`             | whole project         | team whose board `wi list`/`wi tree` show (`--team` overrides) |
| `apiVersion`       | `6.0`                 | REST API version (`5.0` for Azure DevOps Server 2019)          |
| `userIdentity`     | —                     | what `@me` resolves to when assigning (global only); otherwise asked from the server |
| `defaultType`      | `Task`                | type for `wi create` when `--type` is omitted                 |
| `branchTemplate`   | `feature/{id}-{slug}` | branch for `wi worktree`; placeholders `{id}` `{slug}` `{type}` |
| `remote`           | `origin`              | git remote used by `pr checkout` and `pr create`              |
| `requireParentFor` | —                     | comma-separated types that `wi create` requires `--parent` for |
| `buildPipelines`   | —                     | build pipelines `tfs build` lists (names, `\folder\name`, `*` wildcards) |
| `releasePipelines` | —                     | release pipelines `tfs release` shows (names, `\folder\name`, `*` wildcards) |
| `sevenPaceUrl`     | —                     | 7pace address for `tfs worklog`, ending in `/rest`, or `none` (global only); filled in by the check for 7pace |
| `defaultWorklogType` | —                   | worklog type offered first (global only, per collection)      |
| `worklogItemTypes` | —                     | worklog types offered first for single work items, like `1234=Meeting, 5678=Support` (global only, per collection) |

Example project config, safe to commit:

```json
{
  "collectionUrl": "https://ado.example.com/DefaultCollection",
  "defaultProject": "Portal",
  "branchTemplate": "{type}/{id}-{slug}",
  "requireParentFor": ["User Story"]
}
```

### Environment variables

| Variable             | Purpose                                                    |
|----------------------|------------------------------------------------------------|
| `TFS_PAT`            | personal access token; overrides the Keychain (required outside macOS) |
| `TFS_7PACE_USER`, `TFS_7PACE_PASSWORD` | Windows login for `tfs worklog`; overrides the Keychain (required outside macOS) |
| `TFS_COLLECTION_URL` | overrides `collectionUrl` (handy in CI)                    |
| `TFS_ALLOW_INSECURE` | allow `http://` collection and 7pace URLs (development only) |
| `TFS_BROWSER`        | command used to open URLs instead of the system default    |

## Development

```bash
make build      # ./bin/tfs (signed with the hardened runtime on macOS)
make test       # go test -race ./...
make lint       # go vet + golangci-lint
```

The code is organised as:

- `internal/domain` — work item / pull request logic (slugs, filters, trees, branch names)
- `internal/ado` — Azure DevOps Server and 7pace REST clients
- `internal/config` — layered config files
- `internal/keychain` — macOS Keychain storage for the token and the 7pace login (Security framework via purego, no cgo)
- `internal/git`, `internal/browser` — local integrations
- `internal/tui` — Bubble Tea views; `internal/output` — static tables; `internal/ui` — shared styles
- `internal/cli` — Cobra commands, and the cache files the REST clients are given

Releases are built by GoReleaser when a GitHub release is published (with a new `vX.Y.Z`
tag): it attaches the binaries to the release and updates the Homebrew cask in
[ville6000/homebrew-tap](https://github.com/ville6000/homebrew-tap).

## License

[MIT](LICENSE)
