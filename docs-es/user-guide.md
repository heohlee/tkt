# Guía del usuario

[English](../docs/user-guide.md) | **Español**

Un ticket tiene dos lados: la persona que reporta un problema y el equipo que lo trabaja. Lo que
puede hacer cada rol está en [Administración](administration.md#roles).

## Reportar un problema

### Tus tickets

**Tickets** abre **Mis tickets**, agrupados por lo que necesita cada solicitud:

- **Necesitan tu acción**: tickets en espera de tu respuesta y tickets resueltos que esperan tu
  confirmación.
- **Abiertos**: solicitudes que todavía se están trabajando.
- **Cerrados**: plegados al final.

Un punto junto a un título significa que algo cambió desde la última vez que abriste ese ticket.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../docs/images/my-tickets-dark.webp">
  <img src="../docs/images/my-tickets-light.webp" alt="tkt Mis tickets: solicitudes agrupadas por lo que necesitan de vos" width="1440">
</picture>

### Crear un ticket

**Nuevo ticket** pide un título y una descripción, además de:

- **Categoría**: a dónde corresponde la solicitud. Según la instancia, la elegís en la misma
  página o después de elegir en el catálogo.
- **Prioridad**: Baja, Media, Alta o Crítica. Ordena la cola.
- **Archivos adjuntos**: hasta 5 archivos de 10 MB cada uno. El archivo tiene que ser del tipo que
  declara su nombre; un archivo de texto renombrado a `.png` se rechaza.

Recorré las carpetas o buscá en el catálogo por nombre de categoría, descripción o ruta de
carpetas. El selector busca nombres de categorías y rutas de carpetas. Las tarjetas y las
sugerencias muestran la ruta, no una mesa de la categoría: los pasos del flujo determinan
la responsabilidad. Sin JavaScript, los enlaces de carpetas, la búsqueda del catálogo y el
selector nativo de categoría siguen funcionando.

Si la instancia ofrece sugerencias de categoría, son una pista: hasta tres, nunca se aplican solas
y el catálogo sigue disponible.

Una categoría aparece en el selector solo después de guardar su flujo, así que un selector vacío
significa que todavía no hay ninguna categoría con un flujo guardado. Un flujo guardado que
todavía no puede ejecutarse muestra su motivo en lugar de dejar elegir la categoría.

### Responder, poner en espera y confirmar

- Mientras el ticket está abierto, escribí en el compositor y elegí **Responder**. Tu respuesta es
  pública y el equipo recibe una notificación.
- Si el equipo pone el ticket **En espera**, el ticket muestra qué necesitan de vos justo encima
  del cuadro de respuesta. La etiqueta **En espera** junto al título te lleva ahí. Tu respuesta
  termina la espera.
- Cuando el equipo marca el ticket como **Resuelto**, el ticket pregunta **¿Se resolvió tu
  problema?**. Elegí **Sí, cerrar el ticket**, o **No, todavía necesito ayuda** para devolverlo.
  Al devolverlo podés dejar un motivo opcional, que el responsable lee en la actividad y en la
  notificación. Una resolución rechazada reabre el ticket sin su flujo: el equipo lo atiende a
  mano, así que un flujo no puede cerrarlo a tus espaldas.
- Los tickets resueltos y cerrados no tienen caja de respuesta.

Solicitantes y equipo leen los mismos nombres de estado: **Nuevo**, **En curso**, **Resuelto**,
**Cerrado** y **Cancelado**, más la etiqueta **En espera** mientras el ticket espera tu respuesta.
Los mismos nombres aparecen en tu lista, en el ticket, en las notificaciones y en los correos.

## Trabajar en tickets

### Tu cola

**Mi trabajo** lista lo que podés atender:

- **Asignados a mí**
- **Disponibles para tomar**: tickets que esperan en una mesa tuya, cuando el flujo usa
  **Autoasignación**. Elegí **Tomar** en la fila de un ticket para tomarlo.
- **Asignados a compañeros**: los tickets abiertos de tus mesas que tiene otra persona, con quién
  lo tiene y en qué paso está. Si estás en varias mesas, lista todas.
- **Resueltos y cerrados**: tus propios tickets terminados. El ticket terminado de un compañero no
  aparece aquí, pero puedes abrirlo desde su enlace.

El título de cada sección muestra cuántos tickets tiene. La búsqueda y el orden se aplican a todas
las secciones.

En Tickets, el equipo puede elegir **Orden predeterminado**: más recientes, prioridad o urgencia.
Con JavaScript la elección se guarda al cambiarla; sin JavaScript, elegí **Guardar preferencias**. En la cola del equipo, **Ordenar por** cambia el orden para la URL actual
sin cambiar ese valor. La lista agrupada de quien solicita mantiene su orden habitual.

Un flujo **Por menor carga** asigna el ticket a un miembro disponible de la mesa, así que nunca
espera en la lista de disponibles.

### Trabajar un ticket

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../docs/images/ticket-detail-dark.webp">
  <img src="../docs/images/ticket-detail-light.webp" alt="tkt detalle del ticket: descripción, actividad, propiedades y el paso actual del flujo" width="1440">
</picture>

- **Estado** avanza por **Empezar**, **Resolver**, **Cancelar ticket** y **Reabrir**, y ofrece
  solo las acciones válidas para ese ticket.
- **Responder** es público: el solicitante lo lee y recibe una notificación. Marcá **Comentario interno**
  para escribir una nota interna: la caja de respuesta toma el color de los comentarios internos y
  su botón dice **Agregar nota interna**. Una nota interna es solo para el personal y nunca se
  muestra al solicitante, tampoco sus adjuntos.
- **Archivos adjuntos** siguen la regla del comentario al que pertenecen: un archivo de una nota
  interna es solo para el personal y cualquier otro archivo lo ve quien pueda ver el ticket.
- **Propiedades** cambia la prioridad y permite reasignar cuando hay permiso. Elegir a otra
  persona en un ticket asignado abre **Reasignar ticket**, que pide un motivo; la actividad lo
  muestra debajo del cambio. Asignar un ticket sin responsable se guarda enseguida.
  Si como agente pasas tu propio ticket a un compañero de la misma mesa, sigues en él y puedes
  seguir viéndolo. Si al pasarlo pierdes el acceso, el cambio te lleva a tu lista de tickets.

### Los tickets de tu mesa

Como agente, puedes ver todos los tickets de las mesas de las que formas parte, los tenga quien
los tenga y en cualquier estado: la descripción, los pasos, la actividad con las notas internas y
los archivos. La mesa de un ticket es la que nombra su propiedad **Mesa**: la mesa a la que lo
envía su flujo, que conserva cuando se reabre o se cancela. Un ticket que ningún flujo envió a una
mesa no tiene mesa, y solo lo ve quien lo tiene asignado (además de los administradores).

En un ticket que tiene un compañero, **Responsable** en **Propiedades** dice quién es, y la
cabecera ofrece **Reasignármelo** y **Seguir**. Puedes:

- responder y escribir notas internas, con adjuntos;
- seguir el ticket y ser mencionado: la lista de menciones solo ofrece al personal que puede ver
  el ticket, tú incluido;
- quedártelo con **Reasignármelo**, que abre **Reasignar ticket** contigo como nueva persona
  asignada y pide un motivo.

Cambiar el ticket sigue siendo cosa de quien lo tiene: no puedes resolverlo, ponerlo en espera,
reanudarlo, cancelarlo, reabrirlo, completar sus pasos, cambiar su prioridad o su título, ni
asignarlo a otra persona. Estar en una mesa no te envía sus notificaciones: te enteras del ticket
de un compañero solo si lo sigues o te mencionan en él.

Un agente de otra mesa no puede ver el ticket. Salir de una mesa, o ser desactivado, quita ese
acceso en el momento.

En un ticket que todavía espera que su mesa lo tome, cualquier miembro de la mesa puede responder
antes de tomarlo; **Tomar** sigue disponible.

### Poner en espera, resolver y cerrar

- **Poner en espera**, junto a **Resolver** en la cabecera, estaciona un ticket que espera al
  solicitante. La persona ve el motivo que escribís, el reloj de resolución se pausa y el de
  primera respuesta sigue corriendo. **Reanudar** ocupa su lugar mientras el ticket espera y
  termina la espera, y también lo hace una respuesta pública del solicitante.
- **Resolver** pide confirmación al solicitante, como se explica más arriba.
- Un ticket con solicitante no se puede cerrar a mano desde el estado resuelto: solo lo termina la
  confirmación del solicitante o un paso del flujo que cierre el ticket.
- **Cancelar ticket** termina un ticket que nadie va a trabajar. Pide confirmación y un motivo que
  el solicitante va a ver; **Conservar ticket** lo deja como estaba.
  Un ticket cancelado no es trabajo abierto: sale de la pestaña **Sin asignar** y de las cifras de
  pendientes de **Métricas**, y los dos relojes de SLA se detienen en la cancelación. Un hito que
  seguía dentro de su objetivo dice **Detenido** y nunca se informa como incumplido; uno ya
  cumplido sigue **Cumplido**, y uno cuyo plazo ya había vencido sigue **Incumplido**, en el ticket,
  la cola y **Métricas**: cancelar nunca borra un compromiso incumplido.
- **Reabrir**, desde **Resuelto**, **Cerrado** o **Cancelado**, necesita un motivo, que la
  actividad muestra, y devuelve el ticket a **En curso**. Toda reapertura, y toda resolución
  rechazada, termina el flujo del ticket: las personas involucradas lo atienden a mano con
  **Resolver**, **Poner en espera** y respuestas, y resolverlo pide la confirmación del solicitante
  como siempre. El ticket conserva su mesa, y su reloj de resolución vuelve a contar hacia el
  compromiso tomado al crearlo.

### Pasos del flujo

El ticket sigue el flujo que su categoría tenía cuando fue creado, así que editar un flujo nunca
cambia un ticket que ya está en curso. La tarjeta **Pasos** en la actividad del ticket lista todos
los pasos, cuántos están completados y cuál espera ahora. Los pasos están descritos en
[Administración](administration.md#flujos-de-trabajo).

**Enviar a una mesa** le da el ticket a una mesa. Con **Autoasignación**, cualquier miembro de la
mesa lo toma desde **Disponibles para tomar**; con **Por menor carga**, tkt lo asigna al miembro
con menos tickets abiertos.

**Pedir a una persona** espera al solicitante o al responsable. Quien tiene que responder ve la
etiqueta **Es tu turno**, o **Tu mesa** cuando es una toma, y completa el paso en esa tarjeta:

- Las instrucciones del paso aparecen arriba de los campos que pide, y la tarjeta **Pasos** nombra
  el paso por ellas, así quien tiene que actuar lee qué se espera antes de responder.
- Ahí aparecen los campos que pide el paso: texto corto, texto largo, una casilla o una opción de
  una lista. Un campo obligatorio no puede quedar vacío. Completalos y elegí **Completar**.
- Un paso con instrucciones y sin campos es una tarea: leé qué hay que hacer, hacelo y elegí
  **Completar**.
- Cuando es el último paso y el flujo termina resolviendo el ticket, el botón dice **Completar y
  resolver** y pide una **Nota de cierre** opcional. La nota es una respuesta pública, que la
  actividad muestra como la resolución, para que el solicitante la lea antes de confirmar.
- Las respuestas quedan en el ticket, debajo del paso que las pidió.
- Si el paso siguiente manda el ticket a una mesa de la que no formás parte, ya no podés verlo:
  al completar volvés a tu lista de tickets.

El resto ve a quién espera el paso: **Pendiente de <nombre>**, **Pendiente de quien reportó** y
**Pendiente de ti** para quien puede actuar. Un paso que necesita un agente en un ticket que nadie
tiene lo dice, en lugar de dejar el ticket trabado en silencio. Mientras el ticket está **En
espera**, la tarjeta dice **Esperando al solicitante** para todo el equipo; el responsable igual
puede completar el paso.

Cuando se completa el último paso, el flujo termina como esté configurada su categoría: el ticket
queda abierto, se marca como **Resuelto** o se **Cierra**. La tarjeta **Pasos** queda en el ticket
como un resumen corto de solo lectura de la ejecución — qué era cada paso, quién lo completó y
cuándo — sin los controles para completar; las respuestas siguen en la actividad. La propiedad
**Mesa** conserva la última mesa que tomó el ticket.

Un flujo que no llega a su fin lo dice en la misma tarjeta, con los pasos que corrieron tildados y
sin barra de progreso: **Flujo terminado · ticket cancelado** para un ticket cancelado, y **Flujo
terminado · se atiende a mano** cuando el ticket se reabrió o se rechazó su resolución.

Cada entrada de la actividad nombra quién la hizo. Lo que un flujo hace por su cuenta, como pasar
el ticket a **en curso** después de una toma o a **resuelto** cuando se completa el último paso,
va firmado por **Sistema**.

Mientras un ticket está abierto, un cambio que otra persona hace y que podés ver (un comentario,
un cambio de estado o de espera, una asignación, un paso) muestra **Actividad nueva · Actualizar**
justo debajo del título del ticket, en la próxima consulta de la campana. La página nunca se
recarga sola; **Actualizar** pone el ticket al día, te lleva a la entrada más nueva de la
actividad y conserva la respuesta que estás escribiendo, su casilla **Comentario interno** y los
archivos que elegiste.

## Notificaciones y preferencias

La campana reúne lo que pasó en los tickets que podés ver: asignaciones, comentarios nuevos,
cambios de estado, avisos de SLA, esperas y respuestas de resolución.

**Preferencias** guarda el orden de tu lista, el tema Claro, Oscuro o Sistema, si también recibís
notificaciones por email (activado por defecto y útil solo si la instancia tiene email) y tu propia
contraseña cuando la instancia lo permite.

Cambiar la contraseña cierra las demás sesiones; la sesión desde la que la cambiás sigue abierta.

## Si olvidaste tu contraseña

Con el email configurado y la opción activada, la página de inicio de sesión incluye
**¿Olvidaste tu contraseña?**. Escribí tu correo y tkt envía un enlace de un solo uso que vence en
una hora. La respuesta es la misma tenga o no la dirección una cuenta.

El enlace te deja elegir una contraseña nueva, cierra la sesión de la cuenta en todos lados y te
pide iniciar sesión otra vez. Si se envían dos solicitudes para la misma cuenta casi al mismo
tiempo, pueden llegar ambos mensajes y solo funciona el enlace más reciente; los detalles están en
[Administración → Seguridad](administration.md#seguridad).

> [!NOTE]
> Si no llega ningún mensaje, la instancia no ofrece la recuperación o no tiene un servidor de
> correo que funcione.
