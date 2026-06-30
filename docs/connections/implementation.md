# Connections implementation notes

D'après la spec: Lors du déploiement d'une instance, les éléments de la liste 'input' sont insérés dans le data model...

Le sujet ici est 'Comment déterminer cette liste. Deux approche possible:

1. A coup de requêtes plus ou moins sophistiquées sur l'API server. Éventuellement optimisé par l'ajout de label sur les
   objects.

2. En interrogeant une structure en mémoire, structure maintenue par des controllers ad hoc.

En terme de charge pour l'API server, le choix vas dépendre du ratio lecture/écriture. Dans notre cas, considérant qu'un
service peut être utilisé par plusieurs consommateurs, il est plutôt > 1. (Même si l'on reste dans le mêle ordre de
grandeur).

Un autre critère de choix est le fait que la solution 2 permet plus de souplesse quand à la définition, l'implémenation
et les évolutions de la logique de recherche.

Un autre avantage de la solution 2 est d'optimiser la gestion des object compilables (schema, template, ...) en agissant
comme un cache.

Un autre avantage de la solution 2 est de mettre les informations à la disposition de Webhook, qui ne doivent pas
requeter l'API server

La solution 2 sera donc retenue.

La logique de réconciliation est différente suivant les objects.

Pour ConnectionClass, on a un système de type cache, qui ne met à jour la structure mémoire que si l'object k8s à
changé. Ceci pour éviter de refaire des opérations couteuses (Compilation de schéme). Ceci est possible car ce type
d'object ne dépend d'aucun autre.

Pour les Connections, la copie mémoire est complétement reconstruite à chaque réconciliation. Ceci est nécéssaire car il
y a une dépendence à un autre object: Le ConnectionClass Aussi, une réconciliation doit être effectuée pour toute
modification de la ConnectionClass
