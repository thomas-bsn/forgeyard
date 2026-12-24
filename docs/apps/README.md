# Apps

Une **app** = un conteneur Docker lancé depuis une image (publiée, ou construite depuis un Dockerfile ou un dépôt GitHub), avec ses variables d'environnement, sa limite mémoire et son adresse.

Plusieurs conteneurs qui vont ensemble (une base, un job de migration, une API, un front) se déploient en **[projet](projects.md)** depuis un `docker-compose.yml` : chaque service y devient une app. Leurs volumes se [sauvegardent](backups.md) vers un stockage S3. Une app ou un projet se [partage](access.md) avec des viewers et des contributeurs.

## D'où vient l'app

La fenêtre de création (et de configuration) a le formulaire à gauche et, à droite, l'aperçu de l'app (logo, adresse, node) qui suit la saisie, avec les boutons. On choisit la source en haut :

- **Image Docker** : une image publiée (Docker Hub, ghcr.io…), téléchargée par le node.
- **Dockerfile** : collé dans le formulaire (64 Ko max., avec une ligne `FROM`), le node construit l'image (état « Construction de l'image… ») avec `pull=1`, pour reprendre les mises à jour de l'image de base. Le Dockerfile est seul, sans autres fichiers : `COPY` ne trouve rien, le code se récupère avec `RUN git clone` ou `ADD` d'une URL. L'image est nommée `forgeyard/<nom>:<empreinte du Dockerfile>` : un nouveau Dockerfile donne une nouvelle image, déployée sans coupure, et l'agent supprime l'ancienne une fois remplacée (et celle d'une app supprimée). Une construction ratée affiche l'erreur et ses dernières lignes. Le logo automatique est celui de l'image du premier `FROM`.
- **Docker Compose** : un `docker-compose.yml`, déployé en [projet](projects.md) : une app par service.
- **Sandbox** : une machine Linux sans adresse web, à laquelle on se connecte en SSH (voir [Sandbox et SSH](#sandbox-et-ssh)).
- **GitHub** : un dépôt avec un `Dockerfile`, déployé à chaque push sur sa branche (voir [Apps depuis GitHub](github.md)).

Code : `internal/api/apps.go`, `web/src/Apps.tsx`.

## Sandbox et SSH

Une **sandbox** part d'une image Linux ordinaire (Debian 12 par défaut, Ubuntu 24.04, Alpine 3.21 en un clic, ou n'importe quelle image avec un `sh`) et tourne en continu : l'agent remplace sa commande par une boucle d'attente qui s'arrête aussitôt sur `docker stop`. Elle n'a ni port, ni sous-domaine, ni enregistrement DNS, ni route Traefik. Son `/root` est sur un volume du node (`forgeyard-sandbox-<id>`), gardé entre les redéploiements et supprimé avec l'app ; il ne suit pas un changement de node. Le type (app ou sandbox) se choisit à la création.

On s'y connecte par la **passerelle SSH** de Forgeyard, qui sert aussi pour les apps :

```bash
ssh monapp@<ip de Forgeyard> -p 2222            # un shell
ssh monapp@<ip de Forgeyard> -p 2222 uname -a   # une commande, avec son code de sortie
```

- La connexion se termine sur le server (port `2222`), qui l'envoie à l'agent du node par sa connexion habituelle, comme le terminal web : aucun serveur SSH dans le conteneur, un seul port à ouvrir sur la box (vers la machine de Forgeyard), et ça marche pour tous les nodes, même derrière un NAT.
- Le nom d'utilisateur est le **nom de l'app**. Sont acceptées les clés de son propriétaire (et des admins), ajoutées dans Mon profil › Clés SSH (ed25519, ECDSA, RSA de 2048 bits ou plus ; une clé n'appartient qu'à un compte). La clé d'hôte (`ssh_host_ed25519_key`, dans le dossier de données) est créée au premier démarrage.
- La page de l'app donne la commande, avec l'IP publique de l'instance (Réglages › Domaine) ou `FORGEYARD_SSH_HOST` : un domaine derrière le proxy Cloudflare ne laisse pas passer SSH.
- Pas encore : la redirection de ports, le `scp -O` des anciens clients (le `scp` actuel passe par SFTP). Une commande passe par un terminal (sa sortie arrive avec des `\r\n`). Ce qui est tapé avant que le shell soit prêt est gardé (64 Ko).

### SFTP et scp

La même adresse donne accès aux **fichiers du conteneur**, pour toutes les apps (pas seulement les sandbox) :

```bash
sftp -P 2222 monapp@<ip de Forgeyard>
scp -P 2222 ./site.zip monapp@<ip de Forgeyard>:/var/www/
```

- Mêmes clés et mêmes droits que le shell ; l'app doit être en ligne. Chaque connexion est notée dans ses événements.
- L'agent du node copie un petit serveur SFTP dans le conteneur (son propre binaire, statique, dans `/.forgeyard/sftp-server-<empreinte>`, une fois par version de l'agent) et le lance avec `docker exec`, sans terminal ; la session va du server à l'agent par un flux `Tunnel` dédié. Ça marche donc dans toutes les images, même sans shell (distroless, scratch).
- Le serveur tourne avec l'utilisateur du conteneur et part de son `$HOME` : il voit les fichiers comme l'app, volumes compris. Ce qui est écrit hors d'un volume disparaît au redéploiement.
- Un conteneur au système de fichiers en lecture seule refuse la copie du serveur : le client reçoit l'erreur.
- Un agent lancé hors de Linux (un Mac de développement) a besoin d'un binaire Linux de l'agent : `forgeyard-agent-linux-<arch>` à côté de lui (`make build` le fait) ou `FORGEYARD_SFTP_HELPER`.

Code : `internal/agent/sftp.go`, `internal/api/ssh.go`.

## Logo

Chaque app a un logo, au choix (clic sur le logo, sur la page de l'app) :

- **Automatique** (par défaut) : le logo de l'image sur Docker Hub (images officielles), sinon l'avatar de son éditeur (Gravatar de l'organisation ou de l'utilisateur Docker Hub). Le server les télécharge, les réduit en 128 px et les garde en cache (30 jours, 7 jours quand il n'y en a pas). Docker Hub n'a pas d'API documentée pour les logos : sans logo, ou pour une image d'un autre registre (ghcr.io…), c'est l'initiale.
- **Mon image** : envoyée et cadrée en carré.
- **Initiale et couleur**.

Les conteneurs externes ont le logo automatique de leur image.

## Champs

| Champ | Règle |
|---|---|
| Nom | `a-z`, `0-9`, `-`, 32 caractères max., unique. Devient le sous-domaine. Non modifiable. Réservés : `www`, `mail`, `forgeyard` et le sous-domaine de Forgeyard lui-même. |
| Image | ex. `nginx:alpine` (`:latest` ajouté si pas de tag) ; ou un Dockerfile |
| Port | Le port **dans** le conteneur (ex. 3000). Rempli tout seul avec celui que l'image déclare (`EXPOSE`), lu sur son registre sans la télécharger (`internal/registry`, réponses gardées 1 h), ou avec l'`EXPOSE` du Dockerfile. Tapé à la main, il n'est plus remplacé : le formulaire propose alors le port déclaré. Images privées ou registres du réseau local : pas de suggestion. Une fois l'app lancée, l'agent lit les ports TCP sur lesquels elle écoute vraiment (dans `/proc` de l'hôte, sans rien exécuter dans le conteneur, en ignorant ceux liés à `127.0.0.1`) : s'ils ne contiennent pas le port configuré, la page de l'app le signale (« Bad Gateway ») avec un bouton « Utiliser 3000 ». |
| Variables | 100 max., stockées chiffrées |
| Utilisateur | Facultatif : `uid` ou `uid:gid` du conteneur, sinon celui de l'image (voir [droits sur les dossiers de l'hôte](host-permissions.md)) |
| Mémoire | 64 à 16384 Mo, 512 par défaut. C'est la limite du conteneur, et ce que l'app réserve sur son node ([capacité](../nodes/README.md#capacité)) |
| CPU réservé | Facultatif, en cœurs (0,5 = un demi-cœur) : gardé pour l'app sur son node, sans la limiter |

## Création

1. Validation, puis vérification que `nom.domaine` n'existe pas déjà dans le DNS (sinon 409 : ce nom sert déjà à un autre site).
2. **Placement** : un admin choisit la machine dans le formulaire ; sinon (et toujours pour un utilisateur), c'est la **machine recommandée** : celle qui a le plus de mémoire libre, puis le plus de CPU, puis le moins d'apps. Si elle n'a plus assez de [place à réserver](../nodes/README.md#capacité), les autres sont essayées dans cet ordre ; un node choisi qui est plein est refusé. Aucun node en ligne, ou aucun avec assez de place : refus.
3. Création de l'enregistrement DNS (si un fournisseur est configuré). En cas d'échec, l'app est annulée.
4. Envoi de l'état voulu au node, qui télécharge (ou construit) l'image et lance le conteneur (voir [agent](../nodes/agent.md#réconciliation)).

## Actions

| Action | Effet |
|---|---|
| Modifier | Image, port, variables, mémoire, CPU réservé. Nouvelle version déployée sans coupure (voir ci-dessous). |
| Démarrer / Redéployer | Re-télécharge l'image et déploie une nouvelle version sans coupure |
| Arrêter | Arrête le conteneur (il est gardé) |
| Configuration | Même fenêtre que la création : source (image, Dockerfile ou GitHub), port, variables, mémoire ; enregistrer déploie la nouvelle version sans coupure |
| Supprimer | Supprime l'enregistrement DNS créé par Forgeyard, le conteneur, puis ses volumes (sur tous les nodes en ligne, y compris ceux qu'elle a quittés). Si le fournisseur DNS ne répond pas, l'app est quand même supprimée et l'erreur est notée dans les logs du server. |

Sur la page d'une app : une app arrêtée n'a que **Démarrer** (qui la déploie à neuf) ; en marche, **Arrêter** et **Redéployer**. Puis **Configuration**, et « Supprimer l'app… » en lien discret.

Dans la liste, le menu « ⋯ » d'une app (au survol, toujours visible sur mobile) reprend ces actions : ouvrir le site, démarrer ou arrêter, redéployer, changer de node (admins), supprimer.

L'onglet Apps a trois présentations, au choix du superadmin (Réglages › Général) :

- **Nodes à gauche** (par défaut) : la liste des nodes avec leur nombre d'apps et leurs problèmes, le CPU et la RAM du node choisi ; à droite ses apps en cartes (logo, nom, propriétaire, état, adresse) ;
- **Cartes de nodes** : une carte par node en haut (mini-logos de ses apps, problèmes), ses apps en tuiles en dessous ;
- **Icônes** : des onglets de nodes et les apps en grandes icônes avec une pastille d'état.

Par défaut, la liste montre les apps Forgeyard ; les conteneurs externes sont à un clic (filtre de type). Partout « Tous » montre tous les nodes, le node choisi est retenu par le navigateur, les problèmes passent en premier, et on filtre par type (Forgeyard / externes), par état et par recherche (nom, image, propriétaire, projet compose). Un utilisateur ne choisit pas de node : il voit ses apps. Un conteneur externe arrêté avec un code de sortie non nul compte comme « en erreur ».

## États

`pending` (en attente du node), `pulling`, `creating`, `running`, `restarting`, `stopped`, `finished` (elle s'est arrêtée d'elle-même, code 0 : pas un plantage), `exited` (plantée), `error`, et `node-offline` si le node n'est pas connecté. Un service de [projet](projects.md#démarrage) a aussi `waiting` (il attend ses dépendances), `blocked` (l'une d'elles a échoué), et un job `completed` ou `failed`. L'UI rafraîchit toutes les 3 s et affiche aussi le code de sortie, « tuée par manque de mémoire » et le nombre de redémarrages.

## Adresse

- **Avec un domaine** : `https://<nom>.<domaine>`, routée par Traefik (voir [network](../network/README.md)).
- **Sans domaine** : le port de l'app est publié sur un port libre au hasard du node, et l'adresse est `http://<IP du node>:<port>`. L'IP est celle du node, sinon celle des réglages du domaine, sinon (node local) l'hôte de l'adresse de Forgeyard.

## Changer de node

Un admin déplace une app depuis sa page (ligne « Tourne sur … · Changer de node », en haut) ou depuis la liste (menu « ⋯ » de l'app) :

1. l'app démarre sur le nouveau node pendant que l'ancien continue de la servir (« Déplacement depuis … ») ; l'ancien ne remonte plus son état, seul le nouveau le fait ;
2. dès qu'elle est en ligne sur le nouveau node, l'ancien arrête son conteneur ;
3. si les deux nodes n'ont pas la même IP publique, l'enregistrement DNS change tout de suite et l'ancien node la garde encore 6 minutes (le TTL du DNS est de 5 minutes).

Derrière la même box, le relais de la machine de Forgeyard suit : son propre routeur pour l'app reste prioritaire tant qu'elle y tourne, puis le relais vers le nouveau node prend le relais. Les données ne suivent pas : une app qui a des volumes (ou une sandbox) repart vide sur le nouveau node, ses volumes restant sur l'ancien jusqu'à la suppression de l'app ; il faut le confirmer pour la déplacer. Une app arrêtée change simplement de node.

## GPU

Une app peut utiliser les **GPU NVIDIA** de son node (section **Ressources matérielles** du formulaire, à la création ou dans Configuration ; désactivé par défaut) : tous les GPU du node, ou un GPU précis.

- **Détection** : à son démarrage (et à chaque « Vérifier » de la page Nodes), l'agent démarre un petit conteneur (`debian:bookworm-slim`) en demandant à Docker tous les GPU NVIDIA, comme `docker run --gpus all`, et y lance `nvidia-smi` pour les lister (index, UUID, nom, mémoire). Un GPU dans la machine ne suffit pas : il faut que Docker sache le donner à un conteneur (pilote NVIDIA et NVIDIA Container Toolkit ; Docker Desktop avec WSL2 les a). Le node est alors **ok** (avec ses GPU), **unsupported** (Docker refuse, avec la raison) ou **error** ; la carte du node l'affiche.
- **Demande** : gardée avec l'app (`{vendor, all, ids}`), vérifiée par le server (le node doit être ok, les GPU choisis doivent être les siens), puis passée à Docker dans `HostConfig.DeviceRequests` à chaque création du conteneur : redéploiements, nouvelles versions et recréations la gardent. Sans demande, le conteneur est créé exactement comme avant (son hash ne change pas).
- **Placement** : une app avec GPU va sur un node qui en a ; un admin qui choisit un node sans GPU, ou un déplacement vers un tel node, est refusé avec la raison.
- Un conteneur que Docker ne peut pas démarrer avec son GPU affiche : « Docker de ce node ne peut pas donner de GPU aux conteneurs (pilote NVIDIA ou NVIDIA Container Toolkit absent) ».
- **Observabilité** : une app avec GPU a un panneau GPU par carte (utilisation, mémoire, température et consommation quand la carte les donne ; courbes de la dernière heure, moyennes par 15 s). Docker ne mesure pas les GPU par conteneur : ce sont les chiffres du **GPU entier**, partagés avec les autres apps qui l'utilisent, et c'est écrit. Tant qu'une app du node utilise un GPU, l'agent fait tourner un petit conteneur `forgeyard-gpu-monitor` (`nvidia-smi` toutes les 5 s, 64 Mo au plus) et lit sa sortie ; il le supprime quand plus aucune app n'en a besoin.
- C'est un **accès**, pas une réservation : d'autres apps peuvent utiliser le même GPU et sa mémoire. Pas encore : réservations et capacité GPU par node, autres fabricants, GPU dans un projet docker-compose.

Code : `internal/agent/gpu.go`, `internal/api/gpus.go`.

## Volumes

Les **volumes** gardent des dossiers du conteneur quand l'app est redéployée : une base de données, des fichiers envoyés, une configuration. Tout le reste du conteneur repart de zéro.

- Dans le formulaire (création ou Configuration), section **Volumes** : un chemin absolu par volume (`/var/lib/postgresql/data`), 10 au plus. Sont proposés, et ajoutés d'office à la création tant qu'on n'a pas touché à la liste : les lignes `VOLUME` d'un Dockerfile collé, les dossiers que l'image déclare (`VOLUME`, lus sur son registre comme le port), sinon, pour une image connue qui n'en déclare pas (grafana, n8n, ghost, gitea, jellyfin, uptime-kuma, vaultwarden, les images linuxserver.io…), les dossiers que donne sa documentation (`internal/api/knownvolumes.go`). Ils changent avec l'image. Sans rien de connu, le formulaire renvoie vers la page Docker Hub de l'image. Interdits : `/`, `/proc`, `/sys`, `/dev`.
- Sur le node, chaque chemin est un volume Docker nommé d'après l'app et le chemin (`forgeyard-app-3-var-lib-postgresql-data-dc8f97`), étiqueté avec l'app : le conteneur suivant retrouve le même.
- Une app avec des volumes est **arrêtée puis relancée** à chaque redéploiement : deux versions ne doivent pas écrire les mêmes fichiers (deux PostgreSQL sur les mêmes données se corrompent). Quelques secondes de coupure, donc.
- La page de l'app montre chaque volume et sa taille (mesurée par l'agent environ une fois par minute).
- Les volumes ne sont supprimés qu'avec l'app, sur ordre explicite du server (pas quand un conteneur disparaît pour une autre raison : un changement de node ou un état mal reçu ne détruit pas de données). Une sandbox a déjà son `/root` gardé.
- **Sauvegardes** : onglet **Volumes et sauvegardes** de l'app, vers le stockage S3 de l'instance ([sauvegardes](backups.md)).
- Pas encore : copie des données lors d'un changement de node.

## Déploiement sans coupure

Quand une app qui tourne change (redéploiement, nouvelle configuration), l'agent ne supprime pas l'ancien conteneur d'abord (sauf pour une app avec des volumes ou une sandbox, arrêtée puis relancée une fois la nouvelle image sur le node) :

1. il télécharge l'image pendant que l'ancien conteneur sert toujours ;
2. il lance le nouveau à côté (état « Mise à jour sans coupure… ») et attend qu'il soit prêt : « healthy » si l'image a un `HEALTHCHECK`, sinon en marche depuis 5 secondes sans redémarrer (90 secondes au plus) ;
3. chaque version a son propre routeur Traefik, de priorité plus haute que la précédente : dès que Traefik voit la nouvelle, toutes les requêtes y vont ;
4. 3 secondes plus tard, l'ancien conteneur s'arrête (avec son délai de grâce pour les requêtes en cours) et le nouveau prend son nom.

Si la nouvelle version ne démarre pas (elle s'arrête, plante ou n'est pas prête à temps), elle est supprimée et **l'ancienne reste en ligne** ; l'app affiche l'erreur, et la même version n'est pas retentée tant qu'on ne redéploie pas. Mesuré en local : 0 erreur sur 2 286 requêtes pendant 3 redéploiements.

Une app arrêtée, ou sans conteneur, est simplement recréée.

## Versions et retour en arrière

L'onglet **Versions** de la page d'une app liste les **10 dernières versions vraiment mises en ligne**, avec leur date, leur source, leur auteur et celle en cours. **Revenir à cette version** la redéploie. Seulement pour les apps seules : un service de [projet](projects.md) suit le `docker-compose.yml` du projet.

- **Ce qui compte comme version** : l'agent annonce une version quand le conteneur de la génération en cours est prêt (healthcheck « healthy », sinon 5 secondes de marche). Une modification dont le déploiement a échoué n'en est pas une, et relancer la même image avec la même configuration non plus. Une app déjà en place a sa première version dès que son agent est à jour ; un agent plus ancien n'en annonce aucune.
- **Ce qui est gardé** : la source, l'image exacte (`nginx@sha256:…`, ou l'identifiant de l'image construite), le port, la mémoire, le CPU réservé, les chemins des volumes, la demande de GPU, l'utilisateur du conteneur et les variables, chiffrées comme celles de l'app (table `app_versions`).
- **Image publiée** : c'est l'empreinte de l'époque qui est relancée, même si le tag (`:latest`) a changé. Elle est gardée ensuite, au démarrage comme à la modification du reste de la configuration ; **Redéployer**, ou changer d'image, reprend le tag. Si le registre a supprimé cette image et que le node ne l'a plus, le déploiement échoue avec son erreur.
- **Dockerfile** : l'image déjà construite est réutilisée si elle est encore sur le node, sinon elle est reconstruite, et le résultat peut différer (image de base, paquets, code téléchargé). L'agent garde les images des **2 dernières versions remplacées** de chaque app (Dockerfile ou GitHub), sous les noms `forgeyard/<app>:previous-1` et `previous-2` : y revenir est immédiat. Les plus anciennes sont supprimées, et toutes le sont avec l'app.
- **GitHub** : pareil, depuis le commit de la version. Si GitHub ne donne plus accès au dépôt, seule une image encore sur le node peut revenir.
- **Volumes** : leurs données ne reviennent jamais en arrière, la confirmation le dit. Seule la liste des chemins gardés est celle de la version.
- **Variables** : celles de la version sont rétablies. La confirmation donne les **noms** de celles qui changent, reviennent ou disparaissent, jamais les valeurs. Après un transfert, le nouveau propriétaire peut aussi rétablir les anciennes versions, donc leurs variables.
- **Droits** : mêmes contrôles que modifier et démarrer (contributeur au moins ; un viewer voit la liste, sans les noms des variables). Un compte suspendu ou des bind mounts révoqués bloquent le retour ; les bind mounts ne font pas partie d'une version et restent ceux d'aujourd'hui. Si la demande de GPU change, ou l'utilisateur d'une app qui a des bind mounts, il faut être propriétaire ou admin, et le node doit avoir ces GPU.
- **Capacité** : une version qui réserve plus de RAM ou de CPU que l'app aujourd'hui est refusée si le node n'a plus la place, sans rien changer à l'app.
- Le retour est un déploiement ordinaire : sans coupure, et l'ancienne version reste en ligne si celle-ci ne démarre pas. Il démarre une app arrêtée ou suspendue pour crashs.

Code : `internal/api/versions.go`, `internal/agent/versions.go`, `web/src/Versions.tsx`.

## Crashs

Docker relance une app qui s'arrête toute seule (redémarrage `unless-stopped`). Forgeyard compte ces redémarrages, et les arrêts avec un code d'erreur ou par manque de mémoire :

- à chaque crash, le propriétaire est prévenu sur son webhook Discord (au plus une fois toutes les 10 minutes par app) ;
- **3 crashs en 5 minutes** : Forgeyard arrête l'app et la marque **« Suspendue (crashs) »**, avec un événement, et prévient le propriétaire et le salon des admins ;
- Démarrer ou Redéployer la relance et remet le compteur à zéro.

## Observabilité et événements

La page d'une app a trois vues :

- **Observabilité** : CPU et mémoire actuels, redémarrages, et les courbes de la dernière heure ; le survol d'une courbe affiche l'heure et la valeur, la légende la moyenne et le pic. Le **CPU** est mesuré comme `docker stats` : le temps CPU du conteneur rapporté à celui de toute la machine, fois son nombre de cœurs, soit un pourcentage d'**un** cœur (908 % = 9,08 cœurs occupés ; jamais plafonné). Il s'affiche en **cœurs**, avec ce pourcentage et la part de ce que le conteneur peut utiliser : sa limite CPU s'il en a une (`--cpus`, quota ou cœurs réservés, pour un conteneur externe : Forgeyard n'en pose pas), sinon toute la machine. La courbe montre la capacité en pointillés quand elle en approche : la toucher, c'est saturer. Le CPU d'un **node**, lui, est en pourcentage de toute la machine (« 69 % de 4 cœurs »). L'agent mesure chaque conteneur via Docker (`/stats`) toutes les 3 s ; chaque point de la courbe est la **moyenne** de ces mesures sur 15 s, gardée en mémoire par le server (perdue au redémarrage). Une mesure sans mémoire est ignorée : elle veut dire que Docker n'a pas pu lire le conteneur (agent trop ancien, ou noyau sans cgroup mémoire, fréquent sur Raspberry Pi). Une app au repos est vraiment à ~0 % de CPU.
- **Logs** : voir ci-dessous.
- **Événements** : création, DNS, configuration, démarrages et arrêts (avec qui l'a fait), mises en ligne, crashs (code de sortie, manque de mémoire), redémarrages en boucle. Les 200 derniers par app sont gardés en base.

## Conteneurs externes

L'agent liste aussi les conteneurs du node que Forgeyard n'a pas créés (lancés à la main, par docker compose…), toutes les 10 s. Ils apparaissent dans la colonne de leur node avec le badge **externe**, et appartiennent au superadmin.

- Même page qu'une app : **Observabilité** (CPU et mémoire, dernière heure), **Logs** et **Événements** (apparu, recréé, en ligne, arrêté, planté avec son code, redémarre en boucle, et les actions du superadmin), gardés par nom de conteneur pour survivre à un `docker compose up` qui le recrée.
- Les admins les voient ; seul le superadmin peut voir leurs logs, les démarrer, les arrêter ou les redémarrer.
- Les conteneurs de Forgeyard lui-même (server, agent, Traefik) sont exclus : leurs images portent le label `forgeyard.internal`, Traefik `forgeyard.ingress`, et l'agent reconnaît son propre conteneur.
- L'agent revérifie qu'un conteneur est bien externe avant toute action.

## Réseau

L'onglet **Réseau** de la page d'une app montre le **chemin d'une requête**, chaque étape vérifiée avec ce que Forgeyard sait (code : `internal/api/topology.go`, `web/src/Network.tsx`) :

| Étape | Vérifié |
|---|---|
| Visiteur | l'adresse de l'app |
| DNS | le nom est résolu : vers l'IP du node (ou de l'instance), via le proxy Cloudflare, ou ailleurs (avertissement) |
| Entrée | la box ou ton reverse proxy ; un node en mode Traefik derrière la même box que la machine de Forgeyard est signalé (c'est le 404 classique) |
| Relais | pour un node « via la machine de Forgeyard » : le relais existe, la machine de Forgeyard est en ligne, l'IP locale du node est connue |
| Traefik | le node est en ligne, son Traefik tourne, la route vise le port de l'app |
| Conteneur | l'app tourne et écoute vraiment sur ce port ; sinon « Bad Gateway », avec un bouton « Utiliser 3000 » |

Les étapes qu'on ne peut pas vérifier d'ici (redirection de la box) sont marquées comme telles. **Tester maintenant** demande l'adresse depuis la machine de Forgeyard, comme un visiteur (sans suivre les redirections) ; une box qui ne laisse pas une machine de chez soi se joindre par l'IP publique fait échouer ce test sans que l'app soit en cause.

En dessous : les réseaux Docker de l'app (sous-réseau, IP, noms), les apps du même propriétaire sur ces réseaux (les autres conteneurs sont seulement comptés) et ses ports (écoute réelle, route, ports publiés). Être sur le même réseau veut dire **pouvoir** se joindre, pas le faire. Chaque app est joignable sur son node par son nom : `http://grafana:3000`.

Pour une sandbox, le chemin est celui d'une connexion SSH : ton ordinateur → passerelle → agent du node → conteneur.

## Terminal

L'onglet **Terminal** de la page d'une app (et d'un conteneur externe, pour le superadmin) ouvre un shell dans le conteneur, dans le navigateur (xterm.js). L'agent cherche le shell dans les fichiers du conteneur, sans rien y exécuter : `bash`, sinon `sh`, `ash` ou `/busybox/sh`.

- Le navigateur parle au server en WebSocket (`/api/apps/{id}/terminal`) ; le server relaie à l'agent, qui ouvre un `docker exec` avec un TTY. Taille de la fenêtre suivie, couleurs, raccourcis.
- Seules les pages de l'instance peuvent l'ouvrir (Origin vérifiée), pour le propriétaire de l'app ou un admin. Chaque ouverture est notée dans les événements.
- L'app doit être en ligne. Une image minimale (distroless, scratch : `traefik/whoami` par exemple) n'a aucun shell : le terminal le dit au lieu d'ouvrir.

## Logs en direct

- `GET /api/apps/{id}/logs?tail=300` en Server-Sent Events (`/api/admin/nodes/{node}/containers/{id}/logs` pour un conteneur externe). Le server demande à l'agent d'ouvrir les logs Docker (`StartLogs`) et les relaie ; il ferme le flux (`StopLogs`) quand l'onglet se ferme.
- Chaque ligne affiche discrètement sa date et son heure (fournies par Docker).
- L'UI se reconnecte toute seule 2 s après une coupure (« Reconnexion… ») et garde les 2000 dernières lignes.
- Le bouton **En direct** met le flux en pause pour lire tranquillement. Le défilement automatique ne suit que si on est en bas.

## Demandes de bind mounts

À la création d'une app Image Docker, Dockerfile ou Sandbox, l'option **Utiliser des bind mounts** permet de soumettre une demande avec un node précis et, pour chaque montage, une source absolue sur l'hôte, une destination dans le conteneur et un accès en lecture seule (défaut) ou lecture/écriture. Les nodes actifs restent proposés même hors ligne, avec leur disponibilité affichée. La Sandbox conserve son accès SSH/terminal et ne reçoit aucune adresse web. Un Dockerfile est conservé dans la demande et construit seulement après approbation.

La soumission conserve la configuration et les variables chiffrées sans créer d'app ni réserver son nom. **Mes demandes** affiche le suivi et permet d'annuler une demande en attente. Pour modifier une configuration soumise, il faut faire une nouvelle demande. Seul le superadmin accède à la file de traitement, peut révéler explicitement les variables secrètes et refuser avec un motif obligatoire. Les valeurs secrètes ne figurent pas dans les réponses ordinaires.

Seul le superadmin peut vérifier les chemins sur le node, approuver et déclencher la création, ou relancer la même configuration après un échec. Sa propre soumission vaut approbation enregistrée. Les conflits et erreurs restent visibles sur la demande, avec un lien vers l'app et son état de déploiement. Les sources sont vérifiées à nouveau au déploiement ; un dossier manquant n'est jamais créé automatiquement. Un agent ancien ou hors ligne ne peut pas approuver ces accès.

L'autorisation porte sur les montages, pas sur le code : le propriétaire et les admins conservent image, variables, terminal et SSH. Un déplacement ou un changement des montages nécessite une nouvelle approbation ; ces changements restent bloqués tant que leur parcours dédié n'est pas disponible. Les données hôtes ne sont jamais supprimées avec l'app et sont exclues des sauvegardes Forgeyard.

Les demandes couvrent Image Docker, Dockerfile et Sandbox. La prise en charge des projets Compose suit son parcours dédié.
