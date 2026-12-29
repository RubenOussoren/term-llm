# Vendored wterm packages

Unmodified `pnpm pack` output of `@wterm/core`, `@wterm/dom` and `@wterm/ghostty`
(Apache-2.0) from [SamSaffron/wterm](https://github.com/SamSaffron/wterm) commit
`039cfe37c3d34d7e87f3a546d429644c5f777f07`: wterm 0.6.2 plus Kitty Unicode
placeholders, proposed upstream in
[vercel-labs/wterm#384](https://github.com/vercel-labs/wterm/pull/384).

The version is still 0.6.2, which npm also serves **without** placeholders. Once a
release includes them, delete this directory and install that version from npm.

To rebuild from a clean checkout of the commit:

```sh
pnpm install --frozen-lockfile --ignore-scripts
for package in core dom ghostty; do
  pnpm --filter "@wterm/$package" build
  (cd "packages/@wterm/$package" && pnpm pack --pack-destination /path/to/frontend/vendor/wterm)
done
```

Then reinstall the three tarballs with `npm install --save-exact ./vendor/wterm/<file>.tgz`
so `package-lock.json` records their new hashes.
