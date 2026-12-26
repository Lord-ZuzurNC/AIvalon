# AIvalon

🇬🇧 [Read in English](README.md)

![Une discussion dans AIvalon : la première réplique du personnage](docs/screenshots/08-chat-started.png)

AIvalon vous permet de vivre des histoires interactives avec des personnages IA, directement sur votre ordinateur.
Vous choisissez les personnages et jouez votre propre rôle, et l’IA joue le leur.

> **Version bêta (v0.5.2-beta.2) : versions GPU de llama.cpp et modèle de jeu de rôle Mahou.**

> [!WARNING]
> **Vous lancez AIvalon compilé depuis les sources ? Sauvegardez d’abord votre Coffre.** Le code source actuel ne gère plus que les coffres à phrase de passe. La première fois que vous ouvrez le Coffre, il efface définitivement un ancien Coffre à code PIN (créé avec la v0.5.1b ou avant) et tout son contenu : discussions, personnages, grimoires cachés et leurs images. Le démarrage seul n’efface rien. Si une discussion visible utilise un personnage ou un grimoire caché, rien n’est effacé et le Coffre reste verrouillé. Avant d’ouvrir le Coffre, arrêtez AIvalon et copiez `aivalon.db` et `web/static/uploads/`, ou sortez vos éléments du Coffre dans la v0.5.2-beta.2. La v0.5.2-beta.2 distribuée ne change pas.

- Fonctionne sur votre ordinateur, sans compte ni service en ligne obligatoire.
- Importez des personnages tout prêts ou créez les vôtres.
- Générez des images de scènes et cachez vos contenus privés derrière une phrase de passe.

## Installation

Téléchargez la dernière version sur la [page des Releases](https://github.com/Lord-ZuzurNC/AIvalon/releases), ou utilisez les commandes ci-dessous.
**Vous venez de la v0.5.1b ou d’avant ? Sauvegardez d’abord.** Arrêtez AIvalon et copiez `aivalon.db` et `web/static/uploads/` avant de lancer l’installeur. Au premier déverrouillage du Coffre, le texte caché est chiffré, et les versions plus anciennes ne savent pas le lire (voir [Vos données et le réseau](#vos-données-et-le-réseau)).
L’installeur de la v0.5.2-beta.2 télécharge AIvalon, une version de llama.cpp adaptée à votre matériel (GPU ou CPU, voir plus bas) et le modèle qwen-4b-2507-rp-mahou (environ 2,5 Go). Il demande un dossier d’installation et propose de créer un raccourci.

**Windows (PowerShell)**

```powershell
Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/Lord-ZuzurNC/AIvalon/releases/download/v0.5.2-beta.2/windows_install.ps1" -OutFile windows_install.ps1
powershell -ExecutionPolicy Bypass -File windows_install.ps1
```

Le dossier par défaut est `%LOCALAPPDATA%\AIvalon`. L’installeur installe aussi le runtime Visual C++ s’il manque. Ouvrez ensuite un nouveau terminal pour que la commande `aivalon` soit dans le PATH.

**Linux**

```bash
curl -fLO https://github.com/Lord-ZuzurNC/AIvalon/releases/download/v0.5.2-beta.2/linux_install.sh
bash linux_install.sh
```

Le script a besoin de `bash`, `curl`, `tar` et `sha256sum`. Le dossier par défaut est `~/.local/share/aivalon`, et la commande `aivalon` est placée dans `~/.local/bin`.

**Mise à jour :** lancez le nouvel installeur et choisissez le même dossier. Votre base de données et vos fichiers importés sont conservés.

**Prise en charge du GPU.** L’installeur choisit une version de [llama.cpp b13710](https://github.com/ggml-org/llama.cpp/releases/tag/b13710) adaptée à votre matériel :

- NVIDIA : CUDA 12.8 sous Linux, CUDA 12.4 avec son runtime cudart sous Windows.
- AMD : Vulkan sous Linux, ROCm 10 sous Windows.
- Intel : SYCL si disponible.
- Sinon, CPU.

Une version n’est gardée que si `llama-server --list-devices` voit le GPU. Sinon, l’installeur revient à la version CPU. Un téléchargement dont le SHA-256 ne correspond pas arrête l’installeur. Les nouvelles installations, CPU ou GPU, reçoivent [qwen-4b-2507-rp-mahou](https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF) (`Q4_K_M`, 2,50 Go, de Pranavz, quantifié par mradermacher). Il est entraîné au jeu de rôle en anglais, et son français reste à évaluer. Une installation existante garde son modèle Qwen2.5. Sous Linux, ces installeurs ont aussi besoin de `timeout` et `sort`.

## Première discussion

1. Lancez AIvalon avec le raccourci ou la commande `aivalon`. Votre navigateur ouvre `http://127.0.0.1:4140` et affiche un écran de chargement pendant le démarrage de llama.cpp.
2. Le profil de backend **llama.cpp (local)** est prêt. Vous pouvez ajouter un persona dans **Réglages → Persona**. Sans persona, les discussions utilisent un persona « User » intégré.
3. Importez un personnage : dans **Personnages**, cliquez sur ⤓ et déposez le PNG d’une fiche. Par exemple, la [fiche Veyra sur Character Tavern](https://character-tavern.com/character/baconery/veyra) contient un grimoire (lorebook), qui apparaît dans **Mondes**.
4. Ouvrez **Discussions → Nouvelle discussion**. Choisissez le profil, le persona, les personnages et le lorebook, puis cliquez sur **Démarrer la discussion**.

<details>
<summary>Captures de ces étapes</summary>

![Réglages : ajout d’un persona](docs/screenshots/03-settings-persona.png)
![Import d’une fiche de personnage](docs/screenshots/04-character-import.png)
![Liste des personnages après l’import](docs/screenshots/05-characters-list.png)
![Liste des mondes : le lorebook fourni avec la fiche](docs/screenshots/06-worlds-list.png)
![Nouvelle discussion avec tous les choix faits](docs/screenshots/07-new-chat-modal.png)

</details>

Les captures montrent l’interface en anglais.

## Ce que vous pouvez faire

- **Discuter** avec un ou plusieurs personnages dans la même session. Les réponses s’affichent au fil de leur écriture. Vous pouvez régénérer, modifier ou supprimer n’importe quel message, créer une variante de la discussion à partir d’un message, dupliquer une session et lui donner un fond personnalisé.
- **Importer des fiches de personnage** (Character Card V2/V3, PNG ou JSON) depuis un fichier ou une URL. L’import par URL accepte aussi un lien de page ou un identifiant RisuRealm, Chub, Botbooru, Pygmalion, Character Tavern, TavernCard, AI Character Cards ou GitHub.
- **Décrire votre univers** avec des grimoires (lorebooks, World Info) partagés entre les discussions. Un grimoire intégré à une fiche est extrait automatiquement.
- **Jouer votre propre rôle** avec un **persona**. L’IA joue les **personnages**.
- **Générer des images** à partir d’une scène. Installez ComfyUI et un modèle recommandé depuis **Réglages → Image**, ou utilisez un backend AUTOMATIC1111/Forge existant.
- **Cacher du contenu dans le Coffre.** Une phrase de passe masque des discussions, personnages et grimoires dans l’application. Leurs images et leur texte (discussions, fiches de personnage, entrées de grimoire) sont chiffrés en AES-256-GCM avec une clé dérivée par PBKDF2. La phrase de passe ne quitte jamais le navigateur : un coffre à phrase de passe ne fonctionne donc que sur `http://127.0.0.1` ou en HTTPS, pas en HTTP clair sur le réseau local. Une phrase de passe perdue ne peut pas être récupérée par AIvalon. `scripts/vault_decrypt.py` déchiffre les images hors de l’application (voir [Vos données et le réseau](#vos-données-et-le-réseau)).
- **Comparer des modèles dans AIrena**, le banc d’essai de jeu de rôle intégré.
- **Changer la langue de l’interface** (anglais ou français) avec le badge de la barre latérale. Le modèle reçoit aussi la consigne de répondre dans cette langue.

## Commandes

| Commande | Effet |
| --- | --- |
| `aivalon` | Lance AIvalon. Si la même version tourne déjà, elle est réutilisée. |
| `aivalon -o`, `--open` | Ouvre l’instance en cours dans le navigateur, ou la lance. |
| `aivalon -c`, `--check` | Affiche l’état d’AIvalon et de llama-server. |
| `aivalon -r`, `--restart` | Redémarre AIvalon. |
| `aivalon -s`, `--stop` | Arrête AIvalon. |
| `aivalon -u`, `--uninstall` | Supprime l’application mais garde la base de données, les modèles et les fichiers importés. Ajoutez `--all` pour supprimer tout le dossier d’installation, et `-y`/`--yes` pour ne pas demander de confirmation. |
| `aivalon -v`, `--version` | Affiche la version installée. |
| `aivalon -h`, `--help` | Affiche l’aide. |

Quand vous lancez une version plus récente, elle arrête la précédente. Si une ancienne version doit être arrêtée à la main, AIvalon affiche la commande à utiliser.

## Vos données et le réseau

- Par défaut, AIvalon écoute uniquement sur `127.0.0.1`. Vos discussions, fiches et réglages restent dans une base SQLite locale (`aivalon.db` dans le dossier d’installation). Les fichiers importés vont dans `web/static/uploads/`, et l’installation de ComfyUI dans `comfyui/`, à côté de la base.
- Aucun CDN, aucune police web, aucune télémétrie. AIvalon ne se connecte à Internet que pour les actions que vous lancez :
  - les installeurs récupèrent AIvalon et une build épinglée de llama.cpp sur GitHub, une révision épinglée du modèle sur Hugging Face et, sous Windows, le runtime Visual C++ chez Microsoft ; chaque téléchargement d’AIvalon, de llama.cpp et du modèle est vérifié avant usage contre un SHA-256 inscrit dans l’installeur, et le runtime Visual C++ ne s’exécute que s’il porte une signature Microsoft valide ;
  - l’import d’une fiche par URL ne contacte que les hôtes de la liste blanche, modifiable dans **Réglages** ;
  - l’installation de la génération d’images télécharge ComfyUI et uv sur GitHub, PyTorch sur pytorch.org (ou sur le dépôt d’AMD pour ROCm sous Windows) et les modèles sur Hugging Face ;
  - un profil de backend qui pointe vers une API hébergée envoie vos messages à ce service.
- Le Coffre ne chiffre qu’une partie de ce qu’il cache. Dans `aivalon.db`, AES-256-GCM couvre le titre, le résumé, les messages et les réponses alternatives d’une discussion cachée ; la description, la personnalité, le scénario, les salutations, les exemples de dialogue, la note d’auteur et le JSON d’origine d’un personnage caché ; les mots-clés et le contenu des entrées d’un grimoire caché. Les noms, les réglages des entrées, les compteurs, l’état de jeu et les réglages d’une discussion restent en clair. Les images rangées dans `web/static/uploads/vault/` sont chiffrées. Ce qui est caché pendant que le Coffre est verrouillé reste en clair jusqu’au prochain déverrouillage. Une discussion hors du Coffre qui utilise un personnage ou un grimoire caché ne s’ouvre que Coffre déverrouillé. Les avatars de persona et les autres fichiers importés ne sont jamais chiffrés. Toute personne qui peut lire le dossier d’installation peut lire le reste : protégez-le avec votre compte système ou un chiffrement du disque.
- **Anciens coffres à code PIN.** La v0.5.2-beta.2 ouvre encore un coffre créé avec un code PIN (v0.5.1b et avant), dont la clé est un simple SHA-256 d’un sel et du code : avec une copie de la base, on peut essayer tous les codes hors ligne. AIvalon compilé depuis le code source actuel efface un tel coffre et son contenu au premier accès au Coffre, puis demande une nouvelle phrase de passe ; il n’y a plus de pavé de code PIN (voir l’avertissement en haut). `scripts/vault_decrypt.py` ne gère que les coffres à phrase de passe.
- Chiffrer le texte n’efface pas les copies plus anciennes. Des sauvegardes, des instantanés du système de fichiers, un journal SQLite resté sur le disque ou le remappage d’un SSD peuvent encore contenir l’ancien texte en clair. AIvalon active `secure_delete` de SQLite pour effacer les pages libérées dans le fichier de la base lui-même.
- **Sauvegardez avant la mise à jour.** Au premier déverrouillage après la mise à jour, les discussions, personnages et grimoires cachés sont chiffrés en une seule étape. Arrêtez d’abord AIvalon, puis copiez `aivalon.db` et `web/static/uploads/`. Les versions plus anciennes d’AIvalon ne savent pas lire le texte chiffré. Pour revenir à l’une d’elles, sortez d’abord vos éléments du Coffre (cela les déchiffre) ou restaurez cette copie. Restaurer la copie fait perdre tout ce qui a changé depuis. Supprimer le Coffre garde sa phrase de passe tant qu’il reste du texte chiffré. `scripts/vault_decrypt.py` ne déchiffre que les images du Coffre, pas le texte.
- AIvalon n’a pas de connexion par compte et utilise du HTTP non chiffré. Si vous réglez `AIVALON_ADDR` sur une adresse du réseau local, toute personne sur ce réseau peut l’ouvrir et lire tout ce qui n’est pas dans le Coffre.

## Installation avancée

AIvalon n’exécute pas les modèles lui-même. Il fonctionne avec n’importe quel backend compatible OpenAI, comme llama.cpp, Ollama ou une API hébergée. Passez-vous de l’installeur si vous voulez une version GPU, un modèle plus gros ou votre propre backend.

1. Téléchargez [llama.cpp](https://github.com/ggml-org/llama.cpp/releases) (`cuda` pour Nvidia, `vulkan` pour tout GPU, `cpu` sinon) et un modèle **GGUF** :

   | VRAM | Modèle suggéré |
   | --- | --- |
   | ~2 Go | [Qwen2.5-3B-Instruct-GGUF](https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF) (Q4_K_M), un modèle généraliste |
   | ~5 Go | [Huihui-Qwen3-8B-abliterated-v2](https://huggingface.co/huihui-ai/Huihui-Qwen3-8B-abliterated-v2), qui suit bien les fiches |
   | ~9–10 Go | [Huihui-gemma-4-12B-it-abliterated](https://huggingface.co/mradermacher/Huihui-gemma-4-12B-it-abliterated-GGUF), plus cohérent sur les longues scènes |
   | ~16–20 Go | [Dolphin3.0-Mistral-24B](https://huggingface.co/dphn/Dolphin3.0-Mistral-24B), pour les longs textes créatifs |

   Les modèles « abliterated » n’ont plus leur couche de refus, ils sortent donc moins souvent de leur personnage. Les versions instruct classiques fonctionnent aussi.

2. Lancez le serveur en mode routeur pour qu’AIvalon puisse lister les modèles :

   ```sh
   llama-server -cmoe -rea off --sleep-idle-seconds 15 -c 8192 --models-dir <dossier des modèles>
   ```

   `-cmoe` garde les poids MoE sur le CPU, `-rea off` masque le raisonnement, `--sleep-idle-seconds 15` libère la VRAM quand le modèle est inactif, et `-c 8192` fixe la taille du contexte. Gardez le budget de contexte d’AIvalon en dessous de cette taille.
   Pour qu’AIvalon démarre et arrête llama.cpp lui-même, définissez plutôt `AIVALON_LLAMA_BIN` et `AIVALON_LLAMA_MODELS_DIR`. AIvalon utilise alors `--moe-cache-fit` au lieu de `-cmoe` sur un GPU CUDA ou HIP, et `--no-mmproj` pour charger les modèles en texte seul, si votre llama-server prend en charge ces options.

3. Extrayez `aivalon-linux-x64.tar.gz` ou `aivalon-windows-x64.zip`. Gardez le dossier `web/` à côté du binaire et lancez AIvalon depuis ce dossier. SmartScreen peut afficher un avertissement sous Windows parce que le binaire n’est pas signé.
4. Dans **Réglages → Modèles IA**, indiquez l’**URL de base** (par exemple `http://127.0.0.1:9931/v1`) et cliquez sur **Tester la connexion**. Choisissez ensuite un modèle. Pour le jeu de rôle, une température d’environ 1,0 et un Top P d’environ 0,9 sont un bon point de départ.

![Réglages : un profil de backend testé avec un modèle choisi](docs/screenshots/02-settings-backend-profile.png)

## Pour les contributeurs

**Stack :** Go 1.27.4, `net/http`, rendu serveur avec [templ](https://templ.guide), SQLite (`modernc.org/sqlite`, sans cgo) avec des migrations goose appliquées au démarrage, htmx avec SSE, et Pico.css sans classes. Il n’y a ni étape de build JavaScript ni dépendance Node.

```sh
git clone https://github.com/Lord-ZuzurNC/AIvalon.git
cd AIvalon
go build ./cmd/aivalon
./aivalon        # à lancer depuis la racine du dépôt pour trouver web/static/
go test ./...
```

- Après avoir modifié un fichier `.templ`, lancez `templ generate` avec templ v0.3.1118 (`go install github.com/a-h/templ/cmd/templ@v0.3.1118`). Commitez les fichiers `*_templ.go` générés et ne les modifiez jamais à la main.
- Pour changer le schéma, ajoutez un nouveau fichier SQL numéroté dans `internal/db/migrations/`. Ne modifiez jamais une migration déjà publiée.
- Ajoutez chaque texte d’interface dans `web/static/i18n/en.json` et dans `web/static/i18n/fr.json`.
- Lisez [AGENTS.md](AGENTS.md) pour les conventions et les étapes de release, [DESIGN.md](DESIGN.md) pour le système visuel, [PRODUCT.md](PRODUCT.md) pour les objectifs produit et [docs/DESIGN.md](docs/DESIGN.md) pour l’architecture.

### Comparaison d’images AIrena (sources uniquement)

Compilé depuis les sources, AIvalon ajoute AIrena → Comparer les modèles d’image (`/airena/images`) ; aucune version publiée ne l’inclut encore. Choisissez un profil LLM, un profil d’image ComfyUI et une série de 8 scènes : Générale (8 styles, de l’anime au noir) ou Adulte, une série sur adhésion explicite, pour l’illustration adulte de style anime, sur les checkpoints anime uniquement. Le LLM ne reçoit que le contexte synthétique de chaque scène et écrit le prompt. Notez chaque image + ou − pour lancer la suivante. Après une erreur, réessayez ou passez la scène. Vous pouvez mettre en pause et reprendre. Les images sont stockées sans chiffrement dans `aivalon.db`, hors du Coffre. L’export JSON n’inclut pas les images. Les notes n’entraînent rien. Détails dans [docs/DESIGN.md](docs/DESIGN.md#airena-image-comparison).

### Variables d’environnement

| Variable | Défaut | Rôle |
| --- | --- | --- |
| `AIVALON_ADDR` | `127.0.0.1:4140` | Adresse d’écoute. Une adresse hors loopback assouplit la protection contre le DNS rebinding pour les hôtes du réseau local sur le même port. |
| `AIVALON_DB` | `aivalon.db` | Chemin du fichier SQLite. |
| `AIVALON_LLAMA_BIN` | non définie | Chemin de `llama-server`. Si elle est définie avec `AIVALON_LLAMA_MODELS_DIR`, AIvalon démarre et arrête llama.cpp lui-même. |
| `AIVALON_LLAMA_MODELS_DIR` | non définie | Dossier des modèles `.gguf` pour ce processus llama.cpp. |
| `AIVALON_OPEN_BROWSER` | non définie | `1` ouvre le navigateur au démarrage. Les lanceurs de l’installeur la définissent. |
| `AIVALON_I18N_DIR` | `web/static/i18n` | Dossier des fichiers de traduction. |
| `AIVALON_TRANSLATE_TIMEOUT_SECONDS` | `200` | Délai par champ pour traduire les fiches et grimoires importés. |
| `AIVALON_DEMO` | `0` | `1` désactive la génération d’images. |

## Licence

AGPLv3, voir [LICENSE](LICENSE). Vous n’avez aucune obligation si vous utilisez AIvalon pour vous-même. Si vous proposez une version modifiée comme service réseau à d’autres personnes, vous devez publier vos modifications.
