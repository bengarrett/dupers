# dupers

[![PkgGoDev](https://pkg.go.dev/badge/github.com/bengarrett/dupers)](https://pkg.go.dev/github.com/bengarrett/dupers)

Dupers is the blazing-fast file duplicate checker and filename search tool.

- Uses SHA-256 checksums stored in a fast key/value database for accurate duplicate detection
- Safe, automated duplicate deletion with user confirmation
- Multithreaded file processing for maximum performance
- Instant filename and directory path search from the database
- Automated database maintenance with optional user tools
- Cross-platform support (Windows, macOS, Linux)
- Import/export database stores as [CSV](https://en.wikipedia.org/wiki/Comma-separated_values) for sharing
- Optional, interactive terminal UI

## Downloads

Dupers is a standalone portable app with no installation required.

### [Get the latest releases](https://github.com/bengarrett/dupers/releases/latest/)

#### Including for • [Windows](https://github.com/bengarrett/dupers/releases/latest/download/dupers_windows.zip) • [Linux](https://github.com/bengarrett/dupers/releases/latest/download/dupers_linux.gz) • [macOS](https://github.com/bengarrett/dupers/releases/latest/download/dupers_apple_silicon.gz) •

## Quick Start

Launch the interactive terminal UI:

```sh
dupers tui
```

Switch views with `F1`-`F4` (or `Tab` / `Shift+Tab`):

1. **Buckets (`F1`)**: Press `a` to add and index your main folders.
2. **Dupe (`F2`)**: Browse to a file or folder and scan it for duplicates against your index, then optionally delete it.
3. **Search (`F3`)**: Instantly search indexed filenames and paths.
4. **Stats (`F4`)**: View the database statistics and adjust some settings.

![dupers terminal user interface example](tui-1.png)

## Using the CLI

Get started with dupers in just a few commands:

**A note for Windows**: file and directory paths use drive letters with backslashes, e.g. `C:\Users\Name\Documents`.

```sh
# Add your main directories to the database (buckets)
dupers up ~/Documents
dupers up ~/Downloads
dupers up /path/to/your/files

# Find duplicate files
dupers dupe ~/Pictures ~/Documents

# Search for files by name
dupers search "project"

# View database information
dupers database

# Launch the interactive terminal UI
dupers tui
```

## Example usage

#### Dupe check

Run a check to find duplicate photos.

```sh
dupers dupe ~/photos

# dupers        the program name
# dupe          the command to run
# ~/photos     the path containing a collection of files (a bucket)
```

Run a check to see if the photo exists within the photo collection.

```sh
dupers dupe photo.jpg ~/photos

# photo.jpg     the new file to check
# ~/photos      the path containing a collection of files (a bucket)
```

Run a check of the files in Downloads against the collection of stored files.

```sh
dupers dupe ~/Downloads ~/storage

# ~/Downloads  the path containing new files to check
# ~/storage    the path containing a collection of files (a bucket)
```

#### Dupe check multiple locations

Run a check of the files in Downloads against the collections of documents, music and images.

```sh
dupers dupe ~/Downloads ~/documents ~/images ~/music

# ~/Downloads  the path containing new files to check
# ~/documents  a path containing a collection of files (a bucket)
# ~/images     another path containing a collection of files (another bucket)
# ~/music      another path containing a collection of files (and another bucket)
```

#### Search for a filename

Search the database for ZIP files.

Note: options such as `-name` always go before the command.

```sh
dupers -name search .zip

# dupers     the program name
# -name      an option, to search only for filenames
# search     the command to run
# .zip       the search expression
```

Search the database for photos containing '2010' in their file or directory names.

```sh
dupers search "2010" ~/photos

# dupers     the program name
# search     the command to run
# "2010"     the search expression
# ~/photos   the path containing a collection of files (a bucket)
```

## Performance

Due to the nature of duplicate file checking, hardware and operating systems do affect performance.

#### The fast flag

When running dupe checking, a `-fast` flag can significantly improve performance when dealing with extensive file collections. It does this by only running duplicate checks against the database and completely ignoring the files residing on the host system.

###### Dupe command on a large collection using fast mode takes less than a second 😃

```sh
dupers -fast dupe C:\Users\Me\Downloads D:\textfiles
# Scanned 191842 files, taking 901ms
```

###### Dupe command on a large collection normally taking 46 seconds ☹️

```sh
dupers dupe C:\Users\Me\Downloads D:\textfiles
# Checking 51179 of 387859 items...
# Scanned 191842 files, taking 46.3s
```

## Limitations

#### Multiple identical files

The `dupe` command **only shows the first matching file** for a given checksum, since each SHA-256 hash is mapped to a single location path during comparison.

#### Command Prompt directories

The legacy Windows Command Prompt (`cmd.exe`) and Windows PowerShell 5.1 cannot use trailing backslashes with quoted directories. PowerShell 7+ does not suffer this issue.

##### ✔️ Good

```ps
dupers dupe "C:\Users\Ben\Some directory"
```

##### ❌ Incorrect

```ps
dupers dupe "C:\Users\Ben\Some directory\"
```

## Troubleshoot

#### Windows

> `Not enough memory resources are available to process this command.`

This is a misleading generic Windows error that occurs when interacting with the database.
There is no guaranteed fix but try rebooting or running this command:

```sh
# In an administrator console or administrator command prompt.
sfc /scannow
```

## Build

[Go](https://go.dev/doc/install) supports dozens of architectures and operating systems, allowing dupers to [be built for most platforms](https://go.dev/doc/install/source#environment).

```sh
# clone this repo
git clone https://github.com/bengarrett/dupers.git

# access the repo
cd dupers

# target and build the app for the host system
go build

# target and build for OpenBSD
env GOOS=openbsd GOARCH=amd64 go build
```
