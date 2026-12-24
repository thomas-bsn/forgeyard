# Apps depuis GitHub

Une app construite depuis un dépôt GitHub, public ou privé : à chaque push sur sa branche, Forgeyard construit le nouveau commit et le met en ligne.

## Préparer Forgeyard (une seule fois, par un admin)

**Il faut une adresse publique en HTTPS.** GitHub appelle Forgeyard à chaque push : `http://192.168.1.20:8080` ne marche pas, `https://forgeyard.mondomaine.com` oui. Voir [réseau](../network/README.md) pour publier Forgeyard, puis donnez cette adresse dans Réglages › Général.

1. Ouvrez **Réglages › GitHub**.
2. Laissez « Organisation » vide pour que l'app GitHub soit à votre nom, ou tapez le nom de votre organisation GitHub (il faut en être propriétaire).
3. Cliquez sur **Créer l'app GitHub**. GitHub s'ouvre, tout est déjà rempli.
4. Confirmez le nom proposé (il doit être unique sur tout GitHub : changez-le s'il est pris).
5. GitHub vous ramène dans Forgeyard : l'app est « Activée ». Il n'y a aucune clé à copier.

Si l'adresse de Forgeyard change, oubliez l'app dans Réglages › GitHub, supprimez-la sur GitHub (Settings › Developer settings › GitHub Apps) et recommencez : les adresses sont enregistrées chez GitHub à la création. Chacun reconnecte alors son compte et choisit de nouveau ses dépôts.

## Déployer un dépôt

Le dépôt doit contenir un `Dockerfile`.

1. **Nouvelle app › GitHub**, puis **Connecter mon compte GitHub** : un onglet s'ouvre, acceptez, fermez-le.
2. De retour dans le formulaire, cliquez sur **Ajouter des dépôts** et installez l'app GitHub sur votre compte ou votre organisation, en choisissant les dépôts à déployer. Fermez l'onglet : la liste se met à jour.
3. Choisissez le dépôt et la branche. Pour un dépôt qui contient plusieurs projets, indiquez aussi le **dossier du code** (`apps/web`) et le **chemin du Dockerfile** depuis la racine (par défaut `Dockerfile` dans ce dossier).
4. Indiquez le port sur lequel l'app écoute, puis **Créer et démarrer**.

Une app existante passe à GitHub dans sa Configuration, par son propriétaire ou un admin.

## Ce qui se passe à un push

1. GitHub prévient Forgeyard, qui répond aussitôt et relit lui-même le dernier commit de la branche : des messages arrivés dans le désordre ne remettent jamais un ancien commit.
2. Le node télécharge l'archive de ce commit et construit l'image. Le commit est « en cours » sur GitHub.
3. L'image démarre et remplace l'ancienne version [sans coupure](README.md#déploiement-sans-coupure). Le commit passe au vert.
4. Si la construction ou le démarrage échoue, l'ancienne version reste en ligne, le commit passe au rouge et l'erreur est dans les événements de l'app.

- **Redéployer** prend le dernier commit de la branche. Démarrer et les autres réglages gardent le commit en place.
- **Revenir à une version** relance son commit ; le push suivant déploie de nouveau le dernier.
- Un push n'est **pas** déployé, avec un événement qui dit pourquoi, si l'app est arrêtée ou suspendue, si son propriétaire est suspendu, si ses dossiers de l'hôte ont été révoqués, ou si GitHub refuse l'accès au dépôt.
- Un server arrêté avant d'avoir traité un push le traite à son retour. Renvoyer une livraison depuis GitHub n'a d'effet que si elle n'a jamais été traitée : un ancien push renvoyé n'annule pas un retour à une version.
- Une fois l'app en ligne, le commit reste vert, même si le conteneur a une erreur plus tard.
- Si l'app GitHub est réinstallée, ou le dépôt donné à un autre compte, les push ne sont plus déployés : un événement le dit (une fois par jour au plus). Choisissez de nouveau le dépôt dans la Configuration.
- Désinstaller l'app GitHub, lui retirer le dépôt ou le supprimer laisse un événement ; l'app continue de tourner.

## Qui peut déployer quoi

- La liste montre seulement les dépôts que **votre** compte GitHub peut lire et où l'app est installée. Connaître le numéro d'installation de quelqu'un ne donne rien.
- Choisir ou changer le dépôt demande d'être propriétaire de l'app (ou admin). Un contributeur modifie le reste et redéploie.
- L'accès est vérifié au moment du choix, pas à chaque push. Pour le couper : retirer le dépôt de l'app GitHub, ou changer la source de l'app.
- Après un transfert, plus aucun code n'est récupéré tant que le nouveau propriétaire n'a pas ouvert la Configuration et enregistré avec un compte GitHub connecté qui lit ce dépôt.

## Limites

- Un `Dockerfile` est obligatoire (pas encore de détection du langage).
- Le constructeur classique de Docker est utilisé : pas de `RUN --mount` ni d'autres fonctions propres à BuildKit, et `.dockerignore` n'est pas appliqué.
- Les sous-modules et les fichiers Git LFS ne sont pas téléchargés.
- 2 Go et 200 000 fichiers au plus par dépôt, 30 minutes au plus par construction.
- L'agent du node doit être à jour, sinon Forgeyard refuse avec un message.
- Une app avec des dossiers de l'hôte se crée d'abord depuis une image, puis passe à GitHub.

Code : `internal/github` (API de GitHub), `internal/api/github.go`, `internal/agent/github.go`, `web/src/GithubPick.tsx`.
