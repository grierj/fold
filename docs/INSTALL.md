# Installing

For a volunteer setting up their church's site. Allow about 15 minutes. You need:

- A small Linux server (a VPS) with Docker installed. One with 1 GB of memory is plenty.
  Many providers offer a "Docker" image that has it ready.
- A domain or subdomain for the site, such as `groups.yourchurch.org`, and access to its DNS.
- A mail account the site can send from: a [Postmark](https://postmarkapp.com) server token
  (the one we suggest), or the name, port, username and password of a mail server that
  offers encryption.

### Postmark

In Postmark, make a server for the site. Then:

- Under the server's API Tokens, copy its server token. Setup asks for it.
- Under Sender Signatures, add the address the site will send from, such as
  `office@yourchurch.org`, and press the link in the email Postmark sends to it; or verify
  the address's whole domain there. Postmark sends only from an address it has confirmed.
- Under the server's Message Streams, check there is a Broadcasts stream, and create one if
  there is none; its id is usually `broadcast`. Announcements and reminders go on it.

## 1. Point the domain at the server

In your DNS, add an `A` record for the site's name with the server's IP address. It can
take a few minutes to take effect; carry on meanwhile.

If your provider has a firewall in front of the server, let in tcp ports 80 and 443 and udp
port 443, as well as the port you sign in with (ssh, 22). The site's certificate needs 80
and 443.

## 2. Put the files on the server

Find the newest release on the project's
[releases page](https://github.com/grierj/fold/releases), sign in to the server, and paste
this, with that release's number on the `VERSION` line:

```sh
umask 077   # the files made here, .env above all, are readable by you alone
VERSION=0.6.1
mkdir -p ~/fold
cd ~/fold && (
  set -eu
  release="https://raw.githubusercontent.com/grierj/fold/v$VERSION"
  curl -fsSLO "$release/docker-compose.yml"
  curl -fsSLO "$release/Caddyfile"
  curl -fsSLO "$release/.env.example"
  [ -e .env ] || cp .env.example .env
  sed -i "s/^VERSION=.*/VERSION=$VERSION/" .env
)
```

It stops at the first thing that fails and says why. It is safe to paste again: it works only
in the `fold` folder in your home folder, and keeps a `.env` you have filled in, changing only
its `VERSION`.

## 3. Fill in `.env`

Open `.env` in an editor (`nano .env`) and set:

- `DOMAIN`: the site's name, without `https://`.
- `SECRET_KEY`: run `openssl rand -hex 32` and paste what it prints.

`VERSION` is already the release you chose.

Check that only you can read it: `ls -l .env` should start with `-rw-------`. If it does
not, run `chmod 600 .env`.

Save a copy of `.env` somewhere safe, such as the church's password manager. Without the
secret key, the saved mail settings cannot be read on a new server.

## 4. Start it

```sh
docker compose up -d
```

As it starts, Caddy gets the site's HTTPS certificate on its own. That takes about 20 seconds
once the domain points at the server; until then the browser shows a certificate or
connection error. Wait a moment and reload.

## 5. Open the site and finish setup

Get the setup code:

```sh
docker compose exec app /fold setup-code
```

Open your site in a browser, at `https://` followed by your domain (for example
`https://groups.yourchurch.org`). Enter the code, and answer the questions: your
church's name and time zone, your name and email, and the mail settings (with Postmark, the
server token, the address to send from, and the broadcast stream's id if it is not
`broadcast`). The site sends you a test message. Open it in the same browser and setup
finishes at once: you are signed in as the first administrator. Opened anywhere else, such as
on your phone, it shows a **Finish setup** button; press it.

If the test message could not be sent, the page says why. Fix what it says, then press
**Send it again**, or **Change the settings**. Two reasons it often gives:

- The "Send email from" address "is not a Sender Signature on your account": Postmark has not
  confirmed that address. Add it under Sender Signatures and press the link Postmark emails to
  it, or use one it has confirmed.
- A new Postmark account can only send to addresses at the same domain as the "Send email
  from" address until Postmark approves it, so use an address at your church's domain for
  yourself, or wait for approval.

The first time you open an admin page, the site asks you to set up an authenticator app on
your phone (Google Authenticator, Microsoft Authenticator, 1Password, or the iPhone's
Passwords app): scan the QR code, enter the code it shows, and print or save the ten recovery
codes. It takes about two minutes. From then on the admin pages ask for a code from the app
once a month in each browser you use.

## Afterwards

- With Postmark, set up its webhook under Admin, Settings, "Bounces and spam complaints", so
  the site hears about bounces. See `docs/OPERATIONS.md`.
- A backup is taken every night at 3 am, church time. See `docs/OPERATIONS.md` for
  restoring one and for keeping copies off the server.
- To upgrade, paste step 2 again with the new release's number on the `VERSION` line, then run
  `docker compose up -d`. It takes about 10 seconds, and everyone stays signed in. Pasting step 2
  again replaces `docker-compose.yml` and the `Caddyfile` with the release's own, so any changes
  you made to them by hand are lost, and leaves a new `.env.example` beside your `.env`, which it
  keeps. Only when a release changes the database does the site copy the database first; see
  `docs/OPERATIONS.md`, "Upgrading, and going back".
