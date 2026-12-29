## konmon secrets-keygen

Create a post-quantum age key pair for --secrets-age-recipient

### Synopsis

Create a post-quantum age identity (private key) in FILE (mode 0600, not
overwritten) and print its public key (age1pq1...), for
'konmon run --secrets-age-recipient'. The same as 'age-keygen -pq -o FILE'
(age 1.3 or newer); older age versions cannot create such keys.

Keep FILE off the cluster: whoever has it can read every stored version of
the data of the Secrets. Encrypt it with a passphrase if it stays on disk:
  age -p -o FILE.age FILE && shred -u FILE

```
konmon secrets-keygen -o FILE [flags]
```

### Options

```
  -h, --help[=true|false]   help for secrets-keygen
  -o, --output string       File for the private key (created, mode 0600).
```

### Options inherited from parent commands

```
      --db string          Path of the SQLite database. (default "konmon.db")
      --log-level string   Log level: debug, info, warn, error. (default "info")
```

### SEE ALSO

* [konmon](konmon.md)	 - Kubernetes Condition Monitor

