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
  Una resolución rechazada reabre el ticket sin flujo, así que un flujo no puede cerrarlo
  a tus espaldas.
- Los tickets resueltos y cerrados no tienen caja de respuesta.

Tu lista usa las etiquetas **Recibido**, **En curso**, **Resuelto**, **Cerrado** y **Cancelado**.

## Trabajar en tickets

### Tu cola

**Mi trabajo** lista lo que podés atender:

- **Asignados a mí**
- **Disponibles para tomar**: tickets que esperan en una mesa tuya, cuando el flujo usa
  **Autoasignación**. Elegí **Tomar ticket** para tomar uno.
- **Resueltos y cerrados**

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

- **Estado** avanza por **Empezar**, **Resolver**, **Cancelar** y **Reabrir**, y ofrece solo las
  acciones válidas para ese ticket.
- **Responder** es público: el solicitante lo lee y recibe una notificación. **Nota interna** es
  solo para el personal y nunca se muestra al solicitante, tampoco sus adjuntos.
- **Archivos adjuntos** siguen la regla del comentario al que pertenecen: un archivo de una nota
  interna es solo para el personal y cualquier otro archivo lo ve quien pueda abrir el ticket.
- **Propiedades** cambia la prioridad y permite reasignar cuando hay permiso. Reasignar a otra
  persona pide un motivo; tomar un ticket sin asignar, no.

### Poner en espera, resolver y cerrar

- **Poner en espera** estaciona un ticket que espera al solicitante. La persona ve el motivo que
  escribís, el reloj de resolución se pausa y el de primera respuesta sigue corriendo.
  **Reanudar** termina la espera, y también lo hace una respuesta pública del solicitante.
- **Resolver** pide confirmación al solicitante, como se explica más arriba.
- Un ticket con solicitante no se puede cerrar a mano desde el estado resuelto: solo lo termina la
  confirmación del solicitante o un paso del flujo que cierre el ticket. Cancelar termina un ticket
  que nadie va a trabajar y no se puede reabrir.
- Reabrir un ticket cerrado necesita un motivo y lo devuelve a **En curso**.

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
- Las respuestas quedan en el ticket, debajo del paso que las pidió.

El resto ve a quién espera el paso: **Pendiente de <nombre>**, **Pendiente de quien reportó** y
**Pendiente de ti** para quien puede actuar. Un paso que necesita un agente en un ticket que nadie
tiene lo dice, en lugar de dejar el ticket trabado en silencio.

Cuando se completa el último paso, el flujo termina como esté configurada su categoría: el ticket
queda abierto, se marca como **Resuelto** o se **Cierra**. La tarjeta **Pasos** queda en el ticket
como un resumen corto de solo lectura de la ejecución — qué era cada paso, quién lo completó y
cuándo — sin los controles para completar; las respuestas siguen en la actividad. La propiedad
**Mesa** conserva la última mesa que tomó el ticket.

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
