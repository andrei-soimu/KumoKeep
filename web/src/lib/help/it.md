KumoKeep conserva i tuoi file, le note, le foto e le password sul tuo server. Puoi usarlo da questa app web, da un computer Linux e dal telefono. Vedono tutti le stesse cose: una modifica fatta da una parte compare anche nelle altre.

## File

In **File** c'è tutto ciò che conservi, in cartelle, come su un computer.

- **Carica** con il pulsante, oppure trascina i file dal computer sulla pagina. I caricamenti grandi riprendono da dove si erano fermati se la connessione cade. Se c'è già un file con quel nome, ti viene chiesto se sostituirlo o saltarlo.
- **Fai clic su un file** per scaricarlo: prima ti viene chiesta conferma. Il pulsante di download in fondo alla riga scarica subito.
- **Sposta** un elemento trascinandolo su una cartella, o su una cartella del percorso in alto.
- **Rinomina**, **condividi** e **sposta nel cestino** con i pulsanti in fondo a ogni riga. Dopo aver spostato qualcosa nel cestino puoi annullare per qualche secondo.
- Le cartelle **Note** e **Foto** hanno pagine proprie, quindi qui sono nascoste. Attiva **Mostra Note e Foto** in cima a File per vederle.
- In fondo alla barra laterale vedi quanto spazio usi, e quanto ne hai se c'è un limite.

## Link condivisi

Chiunque abbia un link può vedere ciò a cui punta, senza un account. Usa il pulsante di condivisione su un file o una cartella, oppure **Condividi** su un album.

- Aggiungi a un link una **password** e una **data di scadenza** dopo la quale smette di funzionare.
- Il link a una cartella permette di sfogliarla e di scaricare qualsiasi file, o tutto in uno zip. Il link a un album mostra le foto come la pagina Foto: si possono guardare e scaricare in parte o tutte.
- **Il luogo in cui sono state scattate le foto non viene incluso** in ciò che si scarica da un link. I tuoi download lo mantengono.
- **Link condivisi** nella barra laterale elenca tutti i tuoi link, con quante volte sono stati scaricati. Revoca un link lì, o nella finestra di condivisione, e smette subito di funzionare.
- Il link a qualcosa nel cestino resta in pausa finché non lo ripristini. Un link viene eliminato insieme a ciò a cui punta.

## Cestino

I file eliminati vanno nel **Cestino** e vengono eliminati definitivamente dopo 30 giorni. Fino ad allora occupano ancora spazio.

- **Ripristina** rimette un elemento dov'era.
- Seleziona più elementi (Maiusc+clic seleziona un intervallo) per ripristinarli o eliminarli insieme.
- **Svuota cestino** elimina definitivamente tutto ciò che contiene. L'operazione non può essere annullata.

## Note

Le note sono file Markdown nella cartella Note: restano tue, in un formato semplice che qualsiasi editor sa aprire.

- Un **taccuino** è una cartella in Note. Sceglilo a sinistra per vederne le note, oppure cerca in tutte.
- Scrivi in Markdown e passa ad **Anteprima** per vederlo formattato. Le note si salvano mentre scrivi.
- **Collega** un'altra nota con `[[Il suo titolo]]`. Scrivendo `[[` si apre l'elenco delle tue note; se la nota non esiste ancora, un clic sul link la crea. Sotto una nota vedi le note che la collegano.
- Aggiungi **immagini** con il pulsante della barra degli strumenti: vengono salvate accanto alla nota.
- **Elimina un taccuino** con il pulsante del cestino accanto. Le sue note vanno nel cestino, quindi puoi ancora ripristinarle.

## Foto

Foto mostra le immagini e i video nella tua cartella Foto, dai più recenti, raggruppati per mese.

- **Carica** le foto qui e vanno in `Photos/<anno>/<mese>`. Compaiono dopo qualche istante, il tempo di preparare le miniature.
- Fai clic su una foto per vederla a schermo intero: usa le frecce per passare da una foto all'altra, e il pulsante informazioni per vedere quando è stata scattata, la fotocamera, le dimensioni e il luogo (con un link alla mappa).
- **Seleziona** le foto con la casella nel loro angolo (Maiusc+clic seleziona un intervallo), poi aggiungile a un album o spostale nel cestino.
- Gli **album** raccolgono le foto senza spostarle né copiarle. Un album tiene le foto nell'ordine in cui le hai aggiunte, con la prima come copertina; se preferisci, ordinalo per data dello scatto. **Carica** in un album aggiunge le foto anche all'album.
- **Non in un album** mostra solo le foto che non hai ancora messo in nessun album, per aiutarti a sistemarle.
- **Condividi** un album per mandare un link (vedi [Link condivisi](#link-condivisi)).

## Password

Le tue password sono conservate in una cassaforte cifrata che funziona con le app ufficiali di **Bitwarden**: per il telefono, il browser, il computer e la riga di comando. Solo i tuoi dispositivi possono leggerla; il server la conserva cifrata.

Per configurarla:

1. Nella pagina **Password**, scegli **Consenti per un’ora**.
2. In un'app Bitwarden, scegli un server self-hosted e inserisci questo indirizzo: `{origin}/vault`
3. Crea un account con la tua email di KumoKeep e una nuova **password principale**.

La password principale è diversa da quella di KumoKeep e **non può essere recuperata**: se la dimentichi, nessuno può aprire la cassaforte. Scrivila in un posto sicuro.

Nella pagina Password puoi poi vedere quali app hanno effettuato l'accesso e disconnetterle, cambiare la password principale, attivare la verifica in due passaggi per la cassaforte e creare **casseforti condivise** per condividere password con altre persone di questo server.

## App desktop (Linux)

L'app desktop mantiene uguali, nei due sensi, alcune cartelle del computer e alcune cartelle di KumoKeep. Lavora sui file così come sono, quindi puoi usarli con qualsiasi programma.

1. **Installa** il client KumoKeep: su Arch Linux è il pacchetto `kumokeep-client` dell'AUR; altrimenti chiedi a chi gestisce il server. Poi avvia il servizio di sincronizzazione, una volta sola: `systemctl --user enable --now kumokeep-sync`
2. Apri **KumoKeep** dalle applicazioni e inserisci l'indirizzo del server, `{origin}`. Si apre il browser: accedi lì e scegli **Consenti**. La password non viene mai scritta nell'app desktop. Spunta **Scaricare backup cifrati della cassaforte delle password** se vuoi delle copie della cassaforte su questo computer; solo la tua password principale può aprirle.
3. Scegli **Usa le cartelle suggerite** (`~/KumoKeep` per i file, `~/Notes` per le note, `~/Pictures/KumoKeep` per le foto), oppure aggiungi le tue.

Da sapere:

- La sincronizzazione continua in background quando la finestra è chiusa. L'icona nell'area di notifica mostra se è tutto aggiornato.
- Se un file è stato modificato su due dispositivi insieme, si tengono entrambe le versioni: la tua ha "conflict" nel nome.
- Se una sincronizzazione eliminerebbe molti file in una volta, aspetta che tu dica **Lascia procedere**, nel caso sia stato un errore.
- I file eliminati da una parte vanno nel cestino dall'altra (quello del server o quello del computer).
- `kumokeep-sync` funziona anche da terminale, per esempio su un computer senza desktop: `kumokeep-sync login {origin}`, poi `kumokeep-sync add --defaults`.

## App per il telefono

L'app KumoKeep per Android ha i tuoi file, le foto e le note. Chiedi a chi gestisce il server dove trovarla.

1. Inserisci l'indirizzo del server, `{origin}`, il nome utente o l'email e la password. Se usi l'accesso in due passaggi, ti viene chiesto un codice dell'app di autenticazione.
2. **File** funziona come sul web: apri, carica, rinomina, sposta e ripristina dal cestino.
3. **Foto** mostra le tue foto. Attiva il **Backup delle foto** per caricare da solo le foto che scatti: tutte quelle già sul telefono, o solo le nuove. Le foto che hai già in KumoKeep, anche nel cestino, non vengono mai ricaricate. Normalmente aspetta il Wi-Fi. In **Cartelle** disattiva le cartelle del telefono che non vuoi salvare, come quelle delle app di messaggistica.
4. **Note** tiene tutte le note sul telefono, così puoi leggerle e scriverle senza connessione; si sincronizzano quando torni online.

Per le password sul telefono usa l'app Bitwarden (vedi [Password](#password)).

## Il tuo account

- **Dispositivi** elenca i computer, i telefoni e i browser collegati al tuo account. Disconnetti quelli che non riconosci o non usi più. I dispositivi non usati per 30 giorni vengono disconnessi da soli.
- In **Sicurezza** imposti l'**accesso in due passaggi** (una passkey, o un codice di un'app di autenticazione) e crei le **password per le app**.
- Una **password per le app** permette a un file manager o a un'altra app di raggiungere i tuoi file via WebDAV, all'indirizzo `{origin}/dav/`. Ogni app ha la sua, così puoi revocarne una senza cambiare la tua password.
- Gli amministratori vedono anche **Attività**: chi ha effettuato l'accesso, da dove, e altri eventi importanti.
