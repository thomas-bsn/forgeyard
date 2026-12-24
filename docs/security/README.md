# Sécurité

## Secrets chiffrés

- **AES-256-GCM**, avec le nom du réglage comme donnée associée (une valeur chiffrée ne peut pas être recopiée dans un autre réglage).
- Clé : `FORGEYARD_SECRET_KEY` (32 octets en base64), sinon `data/secret.key`, créé au premier démarrage (droits 0600).
- Chiffrés : le Client Secret Discord, les identifiants du fournisseur DNS, les variables d'environnement des apps, l'app GitHub (clé privée, secrets client et webhook) et les tokens GitHub des membres.
- Jamais renvoyés à l'UI : elle sait seulement qu'une valeur est enregistrée.

Garder la clé hors du volume de données (`FORGEYARD_SECRET_KEY`) protège les secrets d'une simple copie de la base.

## Tokens

Tous les tokens (setup, session, join, lien de secours) font 256 bits aléatoires, et la base ne stocke que leur **hash SHA-256**.

| Token | Durée | Usage |
|---|---|---|
| Setup | jusqu'au redémarrage | une fois |
| Session | 30 jours | |
| Join de node | 1 h | une fois |
| Lien de secours | 15 min | une fois |

## Mots de passe

argon2id (19 MiB, 2 passes), 12 caractères minimum.

## Agents

TLS 1.3 mutuel avec la CA privée de Forgeyard, empreinte de la CA vérifiée avant l'envoi du token de join. Détails dans [nodes/join](../nodes/join.md).

## API

- **CSRF** : toute requête d'écriture doit être en `Content-Type: application/json`, ce qu'un formulaire d'un autre site ne peut pas envoyer sans que le navigateur demande l'autorisation. Les cookies sont en SameSite=Lax.
- Corps JSON limités à 1 Mo, champs inconnus refusés (webhook GitHub : 25 Mo en 10 secondes au plus, et quatre à la fois au-delà de 1 Mo, pour que des requêtes non signées ne bloquent pas les push).
- **Limitation** : 10 échecs de connexion ou de join par IP en 15 minutes.
- **Proxies de confiance** : `X-Forwarded-For` / `-Proto` ne sont lus que s'ils viennent d'une IP de `FORGEYARD_TRUSTED_PROXIES` (par défaut `private` : loopback et réseaux privés) ; sinon ils sont effacés. L'IP du client sert à la limitation et à la liste des appareils connectés. Derrière le proxy Cloudflare, ajoutez `cloudflare` (ses plages publiées) : sinon c'est l'IP d'un serveur Cloudflare qui apparaît. Comme Caddy remplace `X-Forwarded-For` quand il ne fait pas confiance à Cloudflare, Forgeyard lit alors l'en-tête `CF-Connecting-IP`, seulement pour une requête venue d'une adresse Cloudflare. Ce n'est pas le défaut, car toute requête passant par Cloudflare pourrait alors choisir son IP.

- **Requêtes vers des registres** : pour remplir le port d'une app, le server lit la config de l'image sur son registre. Le nom vient de l'utilisateur, alors ce client refuse les adresses non publiques (loopback, réseaux privés, link-local), y compris après une redirection ou pour le serveur de jetons.

## GitHub

- **Accès aux dépôts** : un membre prouve son compte par OAuth (`state` à usage unique, lié à sa session). Forgeyard demande à GitHub ce que ce compte peut lire : un numéro d'installation ou de dépôt reçu d'un formulaire ne suffit jamais. Il faut aussi que la personne qui a choisi le dépôt soit encore propriétaire de l'app.
- **Webhook** : route publique, signature HMAC-SHA256 du corps brut comparée en temps constant avant toute lecture du contenu, livraisons déjà vues ignorées.
- **Construction** : le node reçoit un token d'une heure, limité à un dépôt et à `contents: read`, seulement tant que la version n'est pas en ligne. Il n'est ni dans l'image, ni dans les arguments de build, ni dans les journaux. L'archive est vérifiée au passage (chemins et liens qui sortent du dépôt refusés, taille limitée).
- Un `Dockerfile` exécute du code sur le node pendant la construction, comme un Dockerfile collé : qui peut pousser sur la branche le peut aussi.

## Passerelle SSH

- Authentification par clé publique uniquement, vers les apps dont on est propriétaire (ou toutes pour un admin) ; comptes désactivés refusés. La clé présentée doit être exactement celle enregistrée (empreinte SHA256 puis comparaison complète).
- Une connexion qui ne s'authentifie pas compte comme un échec pour son IP (même limite que la connexion web : 10 en 15 minutes), une seule fois même si le client essaie plusieurs clés. La poignée de main doit aboutir en 30 secondes.
- Seuls les canaux de session sont ouverts : pas de redirection de ports. Le seul sous-système accepté est SFTP, qui tourne dans le conteneur de l'app avec son utilisateur, comme le shell. Chaque connexion est notée dans les événements de l'app, et la dernière utilisation de chaque clé est affichée.

## Conteneurs des apps

Pas de mode privilégié, `no-new-privileges`, limite mémoire sans swap, pas de réseau de l'hôte. Les montages de l'hôte ne sont permis qu'après approbation du superadmin, pour des chemins, destinations, modes d'accès et un node précis. Les sources sont vérifiées par l'agent avant approbation puis au déploiement, avec refus des chemins sensibles et sans création automatique de dossier manquant. Les agents anciens ne peuvent pas exécuter ces apps.

L'agent protège les montages internes des conteneurs Forgeyard et ses données d'identité natives. Sur un node local natif, le server transmet aussi son répertoire de données. `FORGEYARD_PROTECTED_HOST_PATHS` permet d'ajouter des chemins hôtes protégés (séparateur du système, `:` sous Linux), notamment pour une installation native répartie ou des secrets supplémentaires. Les chemins réels sont comparés après résolution des liens symboliques, y compris pour les répertoires englobants.

## Limites connues

- Pas d'en-têtes de sécurité HTTP (CSP, HSTS, X-Frame-Options).
- Pas de réseau Docker isolé par utilisateur : toutes les apps d'un node partagent le réseau `forgeyard`.
- Pas d'email ACME configuré pour Let's Encrypt.
