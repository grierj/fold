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
- Under its Message Streams, open the broadcast stream (create a Broadcasts stream if there is
  none; its id is usually `broadcast`). In its Settings, set Unsubscribe handling to None, so
  the site's own unsubscribe link is used: Postmark's own would stop every announcement and
  reminder at once (`docs/DECISIONS.md` R102). Setup checks it and says so if it is not None.

## 1. Point the domain at the server

In your DNS, add an `A` record for the site's name with the server's IP address. It can
take a few minutes to take effect; carry on meanwhile.

## 2. Put the files on the server

Sign in to the server and run:

```sh
mkdir fold && cd fold
umask 077   # the files made here, .env above all, are readable by you alone
curl -fsSLO https://raw.githubusercontent.com/grierj/fold/master/docker-compose.yml
curl -fsSLO https://raw.githubusercontent.com/grierj/fold/master/Caddyfile
curl -fsSL -o .env https://raw.githubusercontent.com/grierj/fold/master/.env.example
```

## 3. Fill in `.env`

Open `.env` in an editor (`nano .env`) and set:

- `DOMAIN`: the site's name, without `https://`.
- `VERSION`: the release to run, from the project's releases page.
- `SECRET_KEY`: run `openssl rand -hex 32` and paste what it prints.

Check that only you can read it: `ls -l .env` should start with `-rw-------`. If it does
not, run `chmod 600 .env`.

Save a copy of `.env` somewhere safe, such as the church's password manager. Without the
secret key, the saved mail settings cannot be read on a new server.

## 4. Start it

```sh
docker compose up -d
```

Caddy gets the site's HTTPS certificate on its own the first time someone visits.

## 5. Open the site and finish setup

Get the setup code:

```sh
docker compose exec app /fold setup-code
```

Open your site in a browser, at `https://` followed by your domain (for example
`https://groups.yourchurch.org`). Enter the code, and answer the questions: your
church's name and time zone, your name and email, and the mail settings. The site sends you
a test message. Open it and press **Finish setup**. You are now signed in as the first
administrator.

The first time you open an admin page, the site asks you to set up an authenticator app on
your phone (Google Authenticator, Microsoft Authenticator, 1Password, or the iPhone's
Passwords app): scan the QR code, enter the code it shows, and print or save the ten recovery
codes. It takes about two minutes. From then on the admin pages ask for a code from the app
once a month in each browser you use.

If the test message does not arrive, the page says why it could not be sent. Change the
settings and send it again. A new Postmark account can only send to addresses at the same
domain as the "send from" address until Postmark approves it, so use an address at your
church's domain for yourself, or wait for approval.

## Afterwards

- A backup is taken every night at 3 am, church time. See `docs/OPERATIONS.md` for
  restoring one and for keeping copies off the server.
- To upgrade, change `VERSION` in `.env` and run `docker compose up -d` again. The site
  copies its database before changing it.
