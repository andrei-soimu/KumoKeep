KumoKeep keeps your files, notes, photos and passwords on your own server. You can use it from this web app, from a Linux computer and from your phone. They all see the same things: a change made in one shows up in the others.

## Files

**Files** has everything you store, in folders, as on a computer.

- **Upload** with the button, or drag files from your computer onto the page. Large uploads pick up where they stopped if the connection drops. If a file with that name is already there, you're asked whether to replace it or skip it.
- **Click a file** to download it: you're asked first. The download button at the end of the row downloads straight away.
- **Move** something by dragging it onto a folder, or onto a folder in the path at the top.
- **Rename**, **share** and **move to the trash** with the buttons at the end of each row. After moving something to the trash you can undo it for a few seconds.
- The **Notes** and **Photos** folders have their own pages, so they're hidden here. Turn on **Show Notes and Photos** at the top of Files to see them.
- The bottom of the sidebar shows how much storage you use, and how much you have if there's a limit.

## Shared links

Anyone with a link can see what it points to, without an account. Use the share button on a file or folder, or **Share** on an album.

- Add a **password** to a link, and an **expiry date** after which it stops working.
- A folder link lets people browse the folder and download any file, or everything as a zip. An album link shows the photos like the Photos page; people can look through them and download some or all of them.
- **Where photos were taken is left out** of everything downloaded through a link. Your own downloads keep it.
- **Shared links** in the sidebar lists all your links, with how often they were downloaded. Revoke a link there, or in the share window, and it stops working at once.
- A link to something in the trash pauses until you restore it. A link is deleted with what it points to.

## Trash

Deleted files go to the **Trash**, and are deleted for good after 30 days. Until then they still count towards your storage.

- **Restore** puts an item back where it was.
- Select several items (shift-click selects a range) to restore or delete them together.
- **Empty trash** deletes everything in it for good. This can't be undone.

## Notes

Notes are Markdown files in the Notes folder, so they're yours in a plain format that any editor can open.

- A **notebook** is a folder in Notes. Pick one on the left to see its notes, or search all of them.
- Write in Markdown and switch to **Preview** to see it formatted. Notes are saved as you type.
- **Link** to another note with `[[Its title]]`. Typing `[[` opens a list of your notes; if the note doesn't exist yet, clicking the link creates it. Under a note you can see the notes that link to it.
- Add **images** with the toolbar button: they're stored next to the note.
- **Delete a notebook** with the trash button next to it. Its notes go to the trash, so you can still restore them.

## Photos

Photos shows the pictures and videos in your Photos folder, newest first, grouped by month.

- **Upload** photos here and they go into `Photos/<year>/<month>`. They take a moment to show up while their thumbnails are made.
- Click a photo to see it full screen: use the arrow keys to move between photos, and the info button for when it was taken, the camera, the size and where it was taken (with a map link).
- **Select** photos with the box in their corner (shift-click selects a range), then add them to an album or move them to the trash.
- **Albums** collect photos without moving or copying them. An album keeps its photos in the order you added them, the first one as the cover; switch it to date taken if you prefer. **Upload** in an album adds the photos to it too.
- **Not in an album** shows only the photos you haven't put in any album yet, to help sort them.
- **Share** an album to send people a link (see [Shared links](#shared-links)).

## Passwords

Your passwords are kept in an encrypted vault that works with the official **Bitwarden** apps: for your phone, your browser, your computer and the command line. Only your devices can read the vault; the server stores it encrypted.

To set it up:

1. On the **Passwords** page, choose **Allow for one hour**.
2. In a Bitwarden app, choose a self-hosted server and enter this address: `{origin}/vault`
3. Create an account with your KumoKeep email and a new **master password**.

The master password is separate from your KumoKeep password, and **it can't be recovered**: if you forget it, nobody can open the vault. Write it down somewhere safe.

On the Passwords page you can then see which apps are signed in and sign them out, change the master password, turn on two-step login for the vault, and create **shared vaults** to share passwords with other people on this server.

## Desktop app (Linux)

The desktop app keeps folders on your computer the same as folders in KumoKeep, both ways. It works with the files as they are, so you can use them with any program.

1. **Install** the KumoKeep client: on Arch Linux it's the `kumokeep-client` package in the AUR; otherwise, ask whoever runs your server. Then start the sync service, once: `systemctl --user enable --now kumokeep-sync`
2. Open **KumoKeep** from your applications and enter your server's address, `{origin}`. Your browser opens: sign in there and choose **Allow**. Your password is never typed into the desktop app. Tick **Download encrypted backups of your password vault** if you want copies of your vault on this computer; only your master password can open them.
3. Choose **Use the suggested folders** (`~/KumoKeep` for your files, `~/Notes` for notes, `~/Pictures/KumoKeep` for photos), or add your own.

Good to know:

- Syncing carries on in the background when the window is closed. The tray icon shows whether everything is up to date.
- If a file was changed on two devices at once, both versions are kept: yours gets "conflict" in its name.
- If a sync would delete a lot of files at once, it waits for you to say **Let it go ahead**, in case it was a mistake.
- Files deleted on one side go to the trash on the other (the server's trash, or your computer's).
- `kumokeep-sync` also works from a terminal, for example on a computer without a desktop: `kumokeep-sync login {origin}`, then `kumokeep-sync add --defaults`.

## Mobile app

The KumoKeep app for Android has your files, photos and notes. Ask whoever runs your server where to get it.

1. Enter your server's address, `{origin}`, your username or email, and your password. If you use two-step sign-in, you're asked for a code from your authenticator app.
2. **Files** works like the web: open, upload, rename, move, and restore from the trash.
3. **Photos** shows your photos. Turn on **Backup** to upload the photos you take, by itself: all those already on the phone, or only new ones. Photos you already have in KumoKeep, even in the trash, are never uploaded again. By default it waits for Wi-Fi. Under **Folders**, turn off the phone's folders you don't want backed up, like the ones messaging apps fill.
4. **Notes** keeps every note on the phone, so you can read and write them without a connection; they sync when you're back online.

For passwords on your phone, use the Bitwarden app (see [Passwords](#passwords)).

## Your account

- **Devices** lists the computers, phones and browsers signed in to your account. Sign out any you don't recognise or no longer use. Devices not used for 30 days are signed out by themselves.
- **Security** is where you set up **two-step sign-in** (a passkey, or a code from an authenticator app) and make **app passwords**.
- An **app password** lets a file manager or another app reach your files over WebDAV, at `{origin}/dav/`. Each app gets its own, so you can revoke one without changing your password.
- Administrators also see **Activity**: who signed in, from where, and other important events.
