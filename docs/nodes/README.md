# Nodes

Un **node** est une machine qui fait tourner des apps. L'admin les ajoute ; les utilisateurs ne choisissent jamais de node.

Code : `internal/api/nodes.go`, `internal/api/localnode.go`, `internal/nodes` (côté server), `internal/agent` et `cmd/agent` (côté agent), `internal/pki`.

- [Rejoindre le PaaS](join.md) : token, certificats, node local.
- [L'agent](agent.md) : connexion au server, réconciliation, métriques, logs.

## États

| État | Signification |
|---|---|
| En attente (`pending`) | Créé dans l'UI, l'agent n'a pas encore rejoint |
| En ligne | L'agent est connecté en ce moment |
| Hors ligne | L'agent a rejoint mais n'est pas connecté. Ses conteneurs continuent de tourner. |

Si l'agent est connecté mais ne joint pas Docker, la carte l'affiche en rouge avec l'erreur de Docker (socket non monté, permission…).

## Capacité

Chaque app **réserve** sur son node sa mémoire maximale et, si elle en demande, du CPU (`internal/api/capacity.go`). Un node peut être réservé jusqu'à :

> (total de la machine − 10 % de marge pour son système) × sur-engagement

- **Ce qui compte** : toutes les apps du node, services de projets compris, même arrêtées ; une app qui change de node compte sur les deux tant que l'ancien la garde. Les conteneurs externes comptent pour la mémoire qu'ils utilisent en ce moment (leur CPU ne compte pas) ; ils comptent pour 0 tant que l'agent n'en a pas donné la liste, juste après sa connexion (moins d'une seconde en général) : une app créée à cet instant peut dépasser la limite.
- **Quand c'est vérifié** : à la création (app, projet, demande de bind mounts approuvée), quand une app ou un projet demande plus de mémoire ou de CPU, et à un changement de node. Jamais au démarrage, au redéploiement ni à une baisse : un node déjà au-dessus de sa limite (après une mise à jour de Forgeyard, ou un sur-engagement baissé) continue de fonctionner, il n'accepte juste rien de plus.
- **Placement** : sans node choisi, le server essaie la machine recommandée, puis les autres. S'il n'y a de place nulle part, ou si le node choisi est plein, c'est refusé, avec ce qui manque.
- **Sur-engagement** : Réglages › Capacité (admins), de 100 à 1000 %, séparément pour la RAM et le CPU, 100 % par défaut. À 150 % de RAM, on accepte moitié plus de réservations que la machine ne peut en servir : utile parce que les apps prennent rarement leur maximum, mais si toutes montent ensemble, la machine manque de mémoire et tue des processus.
- **CPU** : la réservation est un poids, pas une limite : 1024 par cœur réservé (`CpuShares` de Docker), en plus des 1024 que Docker donne à toute app. Quand le CPU manque, l'app en reçoit plus que celles qui réservent moins ; sinon elle prend ce qu'elle veut. Ce n'est donc pas une garantie stricte. Réserver du CPU demande un node en ligne dont l'agent est à la version du server : un agent plus ancien ignorerait la réservation.

La carte du node montre ce qui est réservé, sur ce qui peut l'être. Un total que l'agent n'a pas donné n'est pas vérifié. Pas encore : quotas par utilisateur, réservations de GPU.

## Ajouter une autre machine

Nodes › « + Ajouter un node » ouvre un assistant en quatre étapes (`web/src/Nodes.tsx`, `AddNode`) :

1. **Nom** (`a-z`, `0-9`, `-`, 32 caractères max.), ou « Cette machine » pour activer celle de Forgeyard (rien à installer).
2. **Où est la machine** : **dans mon réseau** (derrière la même box que la machine de Forgeyard) ou **ailleurs** (un VPS, une autre maison : sa propre IP publique).
3. **Qui reçoit les visites de ses apps** (voir [routing](../network/routing.md#les-modes-dentrée-dun-node)) :
   - dans ton réseau : **Traefik de la machine de Forgeyard** (relais, recommandé : rien à configurer) ou **ton reverse proxy** ;
   - dans ton réseau, pour une machine que le réseau local ne joint pas (un PC sous WSL…) : **Tunnel par l'agent** ;
   - ailleurs : **Tunnel par l'agent** (recommandé quand la machine de Forgeyard est un node : aucun port à ouvrir, aucune IP publique), **Traefik de l'agent** (il prend 80/443 et gère le HTTPS) ou **ton reverse proxy**, avec l'IP publique de la machine.

   Avec un reverse proxy, la règle à ajouter est donnée pour Caddy, Nginx, Traefik, Nginx Proxy Manager, HAProxy et Apache, avec le port du Traefik du node (8090 par défaut).
4. **Installer l'agent** : la commande à lancer sur la machine, valable 1 h ; pour une machine de ton réseau, elle contient déjà `--agent-server <IP locale de Forgeyard>:8081`. La fenêtre suit ensuite l'installation et coche :
   - l'agent connecté (système, architecture, CPU) ;
   - Traefik lancé ;
   - Traefik joignable par le chemin des visites : depuis la machine de Forgeyard sur le réseau local (relais, ou ton proxy dans ton réseau), ou sur l'IP publique, port 80 (Traefik de l'agent ailleurs) ; en tunnel, les deux étapes : la machine de Forgeyard joint le port HTTP du server, puis le server joint le Traefik du node par son agent. Derrière ton propre proxy ailleurs, Forgeyard ne peut pas l'essayer : l'onglet Réseau d'une app le fera.

   ```bash
   docker run -d --pull always --name forgeyard-agent --restart unless-stopped \
     -v /var/run/docker.sock:/var/run/docker.sock -v /:/host:ro -e FORGEYARD_HOST_ROOT=/host \
     -v forgeyard-agent:/state \
     ghcr.io/thomas-bsn/forgeyard-agent:latest run --server <adresse> --token <token> --ca sha256:<empreinte> [--agent-server <IP locale>:8081]
   ```

   ou, avec le binaire : `forgeyard-agent join --server … --token … --ca …`.

Le port **8081** du server doit être joignable depuis la machine (connexion directe, jamais à travers un reverse proxy HTTP ni le proxy Cloudflare) :

- **machine dans ton réseau** : la commande contient `--agent-server <IP locale>:8081`, l'agent ne passe pas par internet ;
- **machine ailleurs** : l'adresse de Forgeyard doit résoudre vers votre IP publique (avec Cloudflare : « DNS only », pas le nuage orange) et le port 8081 doit être redirigé sur la box.

Symptôme d'un port 8081 injoignable : le join réussit (il passe par HTTPS) mais le node reste hors ligne, et les logs de l'agent montrent `dial tcp …:8081: i/o timeout`. Pour corriger un node déjà rejoint, relancez son conteneur avec `--agent-server` : son identité est gardée dans le volume `forgeyard-agent`, pas besoin de nouveau token.

## Retirer un node

Refusé tant que le node héberge des apps : déplacez-les ou supprimez-les d'abord.

Si le node est en ligne, son agent **nettoie la machine** avant que le node soit supprimé : il retire les conteneurs des apps et leurs volumes (les données), son Traefik et le réseau `forgeyard`, puis un conteneur éphémère de son image supprime le conteneur de l'agent et son identité (volume `forgeyard-agent`). Les conteneurs que Forgeyard n'a pas créés (Pi-hole, un projet compose…) restent. L'agent de la machine de Forgeyard, géré par Docker Compose, nettoie mais ne se supprime pas.

Ensuite le node est supprimé et son agent déconnecté : s'il revenait, le server refuserait son certificat. Si le node était hors ligne (ou que le nettoyage n'a pas abouti), la page le dit ; on nettoie alors à la main, sur la machine :

```bash
sudo docker rm -f forgeyard-agent forgeyard-traefik forgeyard-agent-previous forgeyard-agent-updater forgeyard-host-ip 2>/dev/null
sudo docker ps -aq --filter label=forgeyard.app | xargs -r sudo docker rm -f
sudo docker volume rm forgeyard-agent
sudo docker volume ls -q --filter label=forgeyard.app | xargs -r sudo docker volume rm
sudo docker volume ls -q --filter name=forgeyard-sandbox | xargs -r sudo docker volume rm
sudo docker network rm forgeyard
```

## Logs et mise à jour de l'agent

Le bouton **Logs de l'agent** de la carte d'un node en ligne montre, en direct, ce que l'agent a écrit depuis son dernier démarrage (il en garde les 1000 dernières lignes), sans se connecter à la machine. Pendant une mise à jour, la carte en suit les étapes : téléchargement de la nouvelle version, puis redémarrage ; un node qui s'absente dans les 10 minutes après l'ordre de mise à jour est affiché « Mise à jour… » et non « Hors ligne ».

## Topologie et tableau

La page Nodes a trois vues (choix retenu par le navigateur) :

- **Cartes** : une carte par machine (ci-dessous).
- **Topologie** : trois colonnes, Internet (les visiteurs), Entrée (la box : IP publique, ports 80/443 et 2222 vers la machine de Forgeyard, domaine), puis chaque node avec son Traefik et ses réseaux Docker en cadres pointillés (le réseau `forgeyard` en violet, ceux des autres conteneurs en orange), les conteneurs dedans (`it-tools :80`, ou `route :80 · écoute :3000` avec un « ! » rouge en cas de problème). Les flèches d'entrée (visiteurs → box → Traefik) et de relais (« relais LAN », autour des nodes) sont toujours là ; les routes vers les apps se montrent avec « Routes ». Cliquer un conteneur allume son chemin et estompe le reste ; « Liens possibles » relie alors le conteneur à ceux qui partagent un de ses réseaux (ils peuvent se joindre, sans dire qu'ils le font) ; « Réseaux » enlève les cadres ; « Conteneurs externes » les ajoute (masqués par défaut). Le panneau de droite détaille le conteneur (IP, alias, réseaux, ports, route, problème et sa correction, « Ouvrir l'app », « Voir le chemin complet ») ou liste les problèmes.
- **Tableau** : une ligne par conteneur, groupée par node : réseaux et IP, ports en écoute, ports publiés, route Traefik, problème. Filtre (nom, image, IP, réseau), problèmes d'abord, conteneurs externes au choix (masqués par défaut, comme dans la Topologie). C'est la vue qui tient avec beaucoup de conteneurs.

Les données viennent de l'agent, qui décrit toutes les 10 secondes les réseaux Docker de son node et, pour chaque conteneur, ses adresses et noms sur chaque réseau, ses ports publiés et ceux sur lesquels il écoute (lus dans `/proc` de l'hôte). Les réseaux par défaut de Docker sans conteneur ne sont pas affichés. Un agent d'avant cette fonction n'envoie rien : la vue le signale.

## Réseau d'un node

Réglé dans la fenêtre « Réseau… » de sa carte :

- **comment arrivent ses visites** : pour la machine de Forgeyard, Traefik ou ton reverse proxy ; pour les autres, relais par la machine de Forgeyard, directement, ou leur propre reverse proxy (voir [routing](../network/routing.md#les-modes-dentrée-dun-node)) ;
- **IP locale** : trouvée par l'agent (un conteneur éphémère sur le réseau de l'hôte la lit) ; s'il n'y arrive pas, le server prend l'adresse d'où l'agent se connecte quand elle est sur un réseau local (10.x, 192.168.x). Sert au relais et à l'exemple de règle pour un proxy ;
- **IP publique** : celle vers laquelle Forgeyard fait pointer le DNS des apps de ce node. Sans objet en relais (le DNS pointe vers la machine de Forgeyard). Vide, c'est celle de Réglages › Domaine des apps : il ne faut la remplir que pour un node qui n'est pas derrière la même box (un VPS, un autre site).

## La carte d'un node

CPU (en pourcentage de toute la machine, « 69 % de 4 cœurs »), RAM et disque en direct ; ses GPU que Docker donne aux conteneurs, ou la raison s'il n'y en a pas (voir [GPU](../apps/README.md#gpu)) (le disque est celui où Docker range ses images et conteneurs, `DockerRootDir`, par exemple le volume de données d'un NAS plutôt que sa petite partition système ; à défaut, la racine de la machine) ; nombre d'apps (dont en ligne) ; conteneurs en cours (apps et conteneurs hors Forgeyard ; ceux de Forgeyard lui-même, l'agent et Traefik, ne comptent pas) ; résumé du réseau. Les logiciels installés hors Docker (Pi-hole installé directement, par exemple) n'apparaissent pas. Les apps et les conteneurs externes de chaque node sont listés dans l'onglet Apps, en choisissant le node (voir [apps](../apps/README.md#conteneurs-externes)).
