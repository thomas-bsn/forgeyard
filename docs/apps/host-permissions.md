# Droits sur les dossiers de l'hôte

Un [bind mount](bind-mount-requests.md) approuvé dit ce que Forgeyard laisse passer. La machine, elle, applique toujours ses propres droits : un dossier approuvé en lecture/écriture reste refusé si l'utilisateur de l'app n'y a pas accès sur l'hôte. Seuls les **numéros** comptent : l'uid 1000 du conteneur est l'uid 1000 de la machine, quels que soient les noms de chaque côté (sauf avec un Docker *rootless* ou `userns-remap`, qui décale les numéros).

## Ce que Forgeyard vérifie

Pour chaque app qui tourne avec des bind mounts approuvés (services de projet compris), l'agent demande au noyau si l'app peut lire chaque dossier, et y écrire s'il est monté en lecture/écriture. Rien n'est écrit dans le dossier.

- L'identité est celle du **processus principal** (uid, gid et groupes du PID 1), pas celle que l'image déclare : beaucoup d'images démarrent en root puis passent à un autre utilisateur.
- La vérification a lieu au démarrage du conteneur, une minute après, puis toutes les 10 minutes ; chaque minute tant qu'un dossier est refusé.
- La page de l'app, et celle du projet pour chaque service, indique le dossier refusé, le mode (lecture, écriture) et l'`uid:gid` concerné.
- Une vérification impossible est annoncée comme telle, jamais comme un refus.

Comment : un conteneur de passage `forgeyard-access-<id>` (image de l'app, mêmes bind mounts, sans réseau) rejoint les processus de l'app, avec le binaire de l'agent copié dedans. Il prend l'identité du PID 1 et appelle `access(2)`. Rien ne s'exécute dans le conteneur de l'app, et ça marche sans shell.

Limites :

- seul le dossier monté est vérifié, pas chaque fichier qu'il contient ;
- une image dont le PID 1 reste root et lance l'app avec un autre utilisateur (s6, supervisord : les images linuxserver.io par exemple) est vérifiée comme root. Ces images ont souvent leurs propres variables, `PUID` et `PGID` ;
- une app qui s'arrête aussitôt lancée peut ne jamais être vérifiée : voir ses logs ;
- un refus décidé par autre chose que les droits du noyau (un service du NAS, par exemple) peut échapper à la vérification.

## Corriger un refus

Forgeyard ne change jamais le propriétaire ni les droits d'un dossier de l'hôte. Deux solutions :

1. **donner l'accès, sur la machine, à l'utilisateur actuel de l'app** (l'`uid:gid` affiché), avec l'outil de partage du NAS, une ACL (`setfacl -m u:10001:rwx /srv/photos`) ou un groupe ;
2. **lancer l'app avec un utilisateur de la machine qui a déjà l'accès**, de préférence un compte dédié.

### Un utilisateur dédié

1. Créer sur la machine un compte ordinaire, réservé à l'app (jamais un compte administrateur), et lui donner accès au seul dossier utile, dans l'interface du NAS ou avec `sudo useradd --system --no-create-home photos`.
2. Lire ses numéros sur la machine : `id photos` répond par exemple `uid=1005(photos) gid=100(users)`. Pour le propriétaire actuel d'un dossier : `stat -c '%u:%g' /srv/photos`.
3. App seule : Configuration › **Utilisateur du conteneur**, `1005:100`. Service d'un projet : `user: "1005:100"` dans le Compose.

Le champ accepte `uid` ou `uid:gid`, en chiffres. Vide, l'app garde l'utilisateur de son image. Avec un `uid` seul, inconnu de l'image, le groupe est 0 (root) : mieux vaut donner les deux. Les groupes secondaires de la machine ne suivent pas : l'accès doit venir de cet uid ou de ce gid.

Un contributeur peut choisir l'utilisateur d'une app sans dossier de l'hôte. Dès qu'elle en a (même avec une autorisation révoquée), seuls le propriétaire et les admins le changent : c'est lui qui décide de ce que l'app atteint sur la machine. Un agent trop ancien pour appliquer ce réglage ne lance pas l'app, et l'erreur le dit.

## Avant de changer d'utilisateur

- **Volumes** : les fichiers déjà écrits restent à l'ancien utilisateur, et Forgeyard ne les modifie pas. Le nouveau peut ne plus pouvoir les lire ou les écrire. Sauvegarder d'abord, puis changer leur propriétaire soi-même (`chown`) si l'image le demande. Revenir à l'ancien utilisateur rend l'accès tel qu'il était.
- **Image** : certaines images supposent root ou leur propre utilisateur (écrire dans `/var/lib/…`, changer d'utilisateur au démarrage) et ne démarrent pas avec un autre. Leur documentation le dit ; beaucoup préfèrent `PUID` et `PGID`.
- **Secrets** : un fichier de clé ou de mot de passe lisible par son seul propriétaire (`0600`) doit l'être par le nouvel utilisateur. Les variables d'environnement ne sont pas concernées.
- **Services d'initialisation** : dans un projet, un job qui prépare un volume (migration, copie de fichiers) écrit avec son propre utilisateur. Lui donner le même `user:` que le service qui lira ces fichiers, ou lui faire donner les droits à la fin.
- **Sandbox** : son `/root` appartient à root ; un autre utilisateur n'y a pas accès.

## UGOS (NAS UGREEN)

Constaté une fois ([#18](https://github.com/thomas-bsn/forgeyard/issues/18)) : une app en uid 10001 ne pouvait pas écrire dans un dossier partagé, et un compte UGOS dédié, autorisé sur ce dossier et utilisé avec son `uid:gid`, le pouvait. **La cause précise du refus n'est pas confirmée**, et rien dans Forgeyard n'est propre à UGOS.

Code : `internal/agent/bind_access.go`, `internal/api/app_user.go`, `web/src/HostAccess.tsx`.
