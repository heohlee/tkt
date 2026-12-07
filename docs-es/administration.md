# Administración

[English](../docs/administration.md) | **Español**

Cómo se administra una instancia: roles, catálogo, flujos de trabajo, SLA, creación de tickets,
email, seguridad, acceso a la API y clientes MCP. Primera cuenta: [Primeros pasos](getting-started.md). Contenedor y
configuración: [Despliegue](deployment.md).

## Roles

Cada rol incluye todo lo que hay debajo.

| Rol | Puede hacer |
| --- | --- |
| **Usuario** | Crear tickets, responder públicamente en sus propios tickets y contestar la confirmación de resolución. |
| **Agente** | Todo lo de Usuario, más trabajar en los tickets asignados o en los que esperan en sus mesas: editar, cambiar de estado, asignar y escribir respuestas públicas y notas internas. Además ve todos los tickets de sus mesas, los comenta, los sigue y puede quedárselos con un motivo. |
| **Administrador** | Todo lo de Agente, más gestionar usuarios (salvo las cuentas administrador y root), mesas, categorías, flujos de trabajo, métricas, usuarios de servicio y claves de API, y toda la configuración excepto Instancia, el email y los interruptores de la API y de MCP. |
| **Root** | Todo, más otorgar y quitar el rol **Administrador**, gestionar Instancia y el email, y encender o apagar la API y los clientes MCP. |

- Los tickets que se pueden tomar dependen de las mesas de cada persona, así que sumá a cada
  agente a la mesa de su categoría. Los tickets asignados aparecen igual.
- Ser miembro de una mesa también da visibilidad: un agente ve todos los tickets de sus mesas, los
  tenga quien los tenga y en cualquier estado, con sus notas internas y archivos, en la web, la
  API y MCP. Puede comentar, seguir, ser mencionado y reasignarse el ticket con un motivo;
  resolver, poner en espera, cancelar, reabrir, completar pasos y editar siguen siendo de quien lo
  tiene asignado. La mesa de un ticket es la que le dio su flujo; un ticket que ningún flujo envió
  a una mesa no tiene mesa. Quitar a un agente de una mesa, o desactivarlo, le quita ese acceso
  en el momento.
- La cuenta root está protegida: nadie más puede editarla, desactivarla ni gestionarla, y root
  cambia su propia contraseña en **Preferencias**.
- Solo root otorga o quita el rol **Administrador**. Ningún administrador puede crear, gestionar
  ni tocar a otro administrador ni a la cuenta root.
- Quien gestiona usuarios puede fijar una contraseña nueva a una cuenta de nivel inferior,
  respetando el mínimo de la instancia.

## Personas

1. Abrí **Usuarios**. Filtrá por **Activos** o **Desactivados**, o buscá por nombre o email.
2. **Nuevo usuario** pide nombre, email y contraseña; la cuenta arranca con el rol **Usuario**.
3. **Desactivar usuario** conserva la cuenta y su historial, impide el inicio de sesión y termina
   las sesiones activas en su próxima solicitud. **Reactivar usuario** lo revierte.

No hay invitaciones ni registro propio: la primera cuenta se crea en `/setup` y pasa a ser root,
y el resto se crea aquí.

## Mesas y catálogo

El catálogo es un árbol de carpetas y categorías, y las mesas son los equipos que las atienden:

```text
Carpeta  →  Carpeta  →  …  →  Categoría  ⇢  Flujo  ⇢  Mesa
```

- Una **carpeta** agrupa categorías y otras carpetas. Las carpetas se anidan sin límite de
  profundidad, y una categoría está en una carpeta o en el nivel superior.
- Una **categoría** agrupa los pedidos que siguen el mismo flujo. Los pasos **Enviar a una
  mesa** de su flujo deciden qué **mesa** atiende sus tickets; la categoría no indica ninguna mesa.
- Una **mesa** es un equipo: tiene miembros y atiende los tickets que los flujos le envían.

Toda instalación arranca con una mesa **General**. Los nombres de carpeta son únicos entre las
carpetas del mismo padre, sin distinguir mayúsculas.

**Categorías** muestra todo el catálogo como un solo árbol y lo edita en el lugar, sin salir de él. Cada fila mantiene visible su menú de acciones ⋯; sus otros botones (**+** en una carpeta, **Propiedades** en una pantalla angosta) aparecen al señalar, enfocar o seleccionar la fila, y quedan siempre visibles en pantallas táctiles. Hacé clic derecho en una carpeta, una categoría o el espacio vacío del árbol (o apretá la tecla de menú o Shift+F10 sobre una fila, o sobre el árbol para el nivel superior) para acceder a las mismas acciones:

| Para | Hacé esto |
| --- | --- |
| Crear | Usá **Nueva carpeta** o **Nueva categoría** en el encabezado: crean donde tenés la selección (dentro de la carpeta seleccionada, o junto a la categoría seleccionada), o en el nivel superior si no hay nada seleccionado. El popover muestra **Crear en: <carpeta>** con un botón de cierre (**Crear en el nivel superior**) para pasar al nivel superior, y el árbol se expande hasta el elemento nuevo. El **+** de una carpeta (**Crear en <carpeta>**) crea dentro de esa carpeta. Cada botón abre un popover anclado sin mover las filas. Con clic derecho en una carpeta o en el espacio vacío elegí cualquiera de las dos acciones para abrir un popover donde apuntaste. Los botones del encabezado fijan el tipo; el **+** de una carpeta (y el menú de clic derecho) además ofrece un selector **Carpeta** / **Categoría** que conserva el nombre. Enter crea el elemento, cierra el popover y selecciona la fila nueva, así sus propiedades quedan a un paso; abrí el popover de nuevo para el siguiente. Esc cierra el popover desde cualquier control interno. |
| Renombrar | Carpetas: hacé doble clic en el nombre para editarlo en la fila, o editá el nombre en **Propiedades**. Categorías: editá el nombre en **Propiedades** (el nombre de una categoría es un enlace a su flujo). En la fila, Enter guarda y Esc cancela; salir del campo guarda un nombre cambiado. No hay tecla de atajo para renombrar. |
| Mover | Usá **Mover a…** en el menú de una fila o su menú contextual para buscar destinos, incluido el nivel superior. Arrastrá una fila por su nombre (o por su manija en una pantalla táctil) hasta una carpeta, o hasta un espacio vacío del árbol del catálogo para moverla al nivel superior. Usá **Cortar** en el menú de una fila o su menú contextual y después **Pegar aquí** en el menú contextual de una carpeta o del espacio vacío; también podés usar Ctrl+X (Cmd+X en macOS) sobre una fila y Ctrl+V sobre una carpeta o el árbol enfocado. Un mensaje flotante abajo muestra qué cortaste; Esc o su **Cancelar** lo cancela. **Mover…** en el menú de la fila solo aparece sin scripts. Cada movimiento ofrece **Deshacer** en un mensaje que se mantiene mientras lo señalás o tiene el foco; Ctrl+Z (Cmd+Z en macOS) sobre el árbol hace lo mismo mientras está visible. |
| Editar detalles | En una pantalla ancha, seleccioná una carpeta o categoría para editar sus propiedades en el inspector fijo de la derecha. Enter enfoca sus campos; la fila no muestra el botón **Propiedades** aquí. **Guardar cambios** mantiene el inspector abierto; **Descartar** restaura los valores guardados. En una pantalla angosta, Enter o el botón **Propiedades** de la fila abre un panel emergente encima o debajo de la fila. En ambas pantallas, **Propiedades** en el menú ⋯ de la fila abre su editor; el nombre de una categoría sigue siendo un enlace a su flujo. Ambas vistas editan nombre y descripción, además de las palabras clave de categorías, y enlazan al flujo y al SLA. Cambiar de selección pide confirmación antes de descartar un borrador; cambiar el tamaño de la pantalla lo conserva. |

Los atajos de Cortar y Pegar se muestran en el menú ⋯ (Ctrl+X y Ctrl+V; Cmd en macOS). Las flechas navegan el árbol. Los campos de texto conservan cortar y pegar normales.

Las filas del árbol no muestran cantidades de tickets ni autores del flujo. Las carpetas no muestran cantidades ni «Vacía» debajo del nombre; las filas profundas conservan su ruta.

Las carpetas y categorías quedan en orden alfabético, así que mover es cambiar de carpeta, no de
posición. Una carpeta no puede ir dentro de sí misma ni de una de sus carpetas, y solo se puede
eliminar vacía. Un cambio rechazado conserva lo que escribiste y explica por qué. Eliminar pide
confirmación y no se puede deshacer. **Requiere atención** muestra las categorías sin flujo
publicado y las categorías cuyo flujo publicado no puede ejecutarse.

**Mesas** tiene su propia pantalla: lista cada mesa con sus agentes, las categorías cuyo flujo le
envía tickets y sus tickets abiertos, y su panel crea, renombra y asigna miembros a una mesa. Los
miembros de una mesa necesitan rol Agente o superior, así que el panel solo lista agentes y
administradores activos y nunca ofrece a un solicitante. Para sumar a alguien que todavía no lo
es, cambiá su rol en **Usuarios**; la pantalla de la mesa nunca lo cambia por vos. No se puede
eliminar una mesa que todavía usa un flujo o el historial de asignaciones. Sumar a alguien a una
mesa le deja ver todos sus tickets; quitarlo se lo quita en el momento.

Quien reporta solo ve las carpetas que llevan a una categoría que acepta tickets. Una carpeta que
solo contiene otra carpeta se saltea y se muestra la ruta completa.

Al actualizar desde una versión con departamentos, cada categoría queda donde estaba: cada
departamento pasa a ser una carpeta y cada mesa una carpeta dentro de ella, con la categoría
adentro. Las carpetas copiadas del departamento y la mesa **General** iniciales se eliminan si
quedaron vacías.

Cada categoría tiene **Palabras clave para sugerencias** para el motor local y objetivos de
**SLA** propios o de la instancia. Acepta tickets cuando su flujo está guardado: guardar es lo que
publica el flujo con el que corren los tickets nuevos.

## Flujos de trabajo

1. Abrí **Configurar flujo** en una categoría y agregá sus pasos: **Enviar a una mesa** o
   **Pedir a una persona**.
2. Elegí qué pasa en **Cuando termina el flujo**: **Dejar abierto**, **Resolver el ticket** o
   **Cerrar el ticket**.
3. **Guardar**. Guardar lo publica: los tickets nuevos corren con él, la barra de guardado
   pasa a decir **Guardado** y el encabezado de la página dice **Guardado por** quién lo guardó y
   cuándo.
4. Creá un ticket en la categoría para confirmar que corre los pasos guardados.

- No hay borrador. tkt versiona cada guardado por debajo, y el editor nunca muestra un número de
  versión: solo se lee **Guardado**. Cada ticket conserva los pasos con los que fue creado, así
  que una edición nunca cambia un ticket que ya está en curso.
- Un guardado lleva por debajo la versión en la que se basó. Si otra persona guardó antes, tkt
  rechaza el guardado, mantiene la edición en pantalla y muestra **Otra sesión guardó este flujo
  mientras lo editabas.** con el flujo más reciente en lugar de pisarlo.
- Todo hallazgo de validación impide guardar, y la barra de guardado los cuenta (**1 problema
  impide guardar**). Mientras un hallazgo está en la página, **Guardar** queda inhabilitado: la
  respuesta repetiría la misma página. Editar el paso al que pertenece el hallazgo lo borra y
  habilita **Guardar** otra vez, así un guardado rechazado siempre queda a una edición de poder
  reintentarse. Cada hallazgo se muestra en el paso al que pertenece o, cuando no pertenece a
  ninguno, como un flujo sin ningún paso, en la página: un paso de persona sin instrucciones ni
  campos, un paso de mesa sin mesa, una mesa sin miembros activos, dos campos con la misma clave y
  una selección única con menos de dos opciones.
- Un paso **Enviar a una mesa** muestra en su selector cuántos miembros activos tiene cada mesa y
  marca con **sin miembros** la que no tiene ninguno, así una mesa sin personal se ve antes de que
  el guardado la rechace.
- Reordená arrastrando una tarjeta por su manija (⋮⋮), apretando Alt+Flecha arriba o
  Alt+Flecha abajo sobre un paso enfocado, o con los botones **Mover el paso N arriba** y
  **Mover el paso N abajo** de la tarjeta.
- **Reutilizar un flujo** copia aquí los pasos de otra categoría y los guarda; reemplaza el flujo
  de esta categoría.
- Editar sin guardar hace que la barra de guardado diga **Cambios sin guardar**. **Descartar
  cambios** vuelve al último flujo guardado, y salir de la página con cambios sin guardar pregunta
  **¿Salir sin guardar?** con **Quedarme** y **Descartar cambios**.
- El editor necesita JavaScript: edita toda la definición en la página y la guarda en una sola
  solicitud.

| Paso | Qué hace |
| --- | --- |
| **Enviar a una mesa** | Enruta el ticket a una mesa. Con **Autoasignación**, cualquier miembro activo de la mesa lo toma desde su cola de disponibles. Con **Por menor carga**, tkt lo asigna al miembro activo con menos tickets abiertos. |
| **Pedir a una persona** | Pide al **Solicitante** o al **Responsable** **Instrucciones** u opcionalmente campos de cuatro tipos: **Texto corto**, **Texto largo**, **Casilla** y **Selección única**. Cada campo es opcionalmente **Obligatorio**, y una selección única se responde desde sus **Opciones**, una por línea. Un paso con instrucciones y sin campos es una tarea: la persona la hace y la marca como completada. |

Al actualizar a esta versión se eliminan los flujos existentes y sus ejecuciones en curso
(migración 0049): cada categoría arranca sin flujo, así que configurá y guardá el suyo antes de
que vuelva a aceptar tickets. Las entradas del historial escritas por las tareas manuales
eliminadas conservan solo su título.

## Acuerdos de nivel de servicio

El SLA está desactivado hasta habilitarlo en **Configuración → Tickets y SLA**, que también
guarda los valores de la instancia.

| Ajuste | Por defecto | Efecto |
| --- | --- | --- |
| Objetivos de **Primera respuesta** y de **Resolución** | uno por prioridad, de Baja a Crítica | Se congelan en cada ticket nuevo. |
| **Umbral de aviso** | 80% | Parte del objetivo transcurrida antes de marcar el ticket en riesgo. |
| **Cierre automático de tickets en espera** | desactivado | Desde dos días hábiles, tkt avisa al solicitante un día hábil antes de cerrar el ticket que espera su respuesta y lo cierra si nunca responde. Una ventana de un día cierra sin aviso. |
| **Horario laboral** | lunes a viernes, 09:00 a 18:00, UTC | Zona horaria, días laborables y franja diaria del reloj. |

- Los valores de la instancia no modifican las categorías existentes: cada una conserva sus
  objetivos o los restablece a los de la instancia.
- Las ediciones valen solo para tickets nuevos, y un ticket creado con el SLA desactivado no
  tiene compromiso.
- La espera pausa solo el reloj de resolución; el de primera respuesta sigue corriendo.

## Creación de tickets y sugerencias de categoría

**Configuración → Tickets y SLA** también define cómo se elige la categoría: **Una sola página**
(por defecto) muestra el formulario con el selector, y **Dos pasos** muestra primero el catálogo
y después el formulario con la categoría fija.

| Motor | Comportamiento |
| --- | --- |
| **Desactivadas** (por defecto) | Sin sugerencias; cada persona elige del catálogo. |
| **En este servidor** | Compara el texto con nombres, descripciones y **Palabras clave para sugerencias** de las categorías, y con los nombres de las carpetas de su ruta. Los nombres de las mesas no se usan para sugerir categorías. Nada sale de tkt. |
| **Modelo de decisión** | Envía el texto y la lista de categorías a un endpoint externo que implementa `POST /decisions`. |

Las sugerencias son orientativas: hasta tres, las elige la persona y nunca se aplican solas. Sin
una coincidencia con confianza suficiente, el selector sigue siendo el catálogo.

El modelo de decisión recibe **el texto que la persona escribió sobre el problema (título y
descripción, hasta 4.000 caracteres) y el nombre y la descripción de cada categoría ofrecida**.
Nunca recibe el nombre ni el email de quien pide, los adjuntos ni el historial del ticket. La
respuesta se corta a los dos segundos; si el modelo falla, rechaza o queda por debajo de su
umbral de confianza, esa sugerencia sale del motor local.

La URL del endpoint, el modelo y la clave de API se guardan cifrados como la contraseña SMTP.
**Probar ahora** muestra un texto de ejemplo sin guardar nada.

Una prueba del 23 de octubre de 2026 usó 52 categorías y 226 descripciones de problemas en español
e inglés. El acierto indica en cuántas de las 206 descripciones con categoría esperada esta apareció
primera; la latencia cubre la solicitud de sugerencia completa.

| Motor | Acierto en la primera opción | Latencia mediana |
| --- | --- | --- |
| **En este servidor**, con palabras clave | 48% | 17 ms |
| **En este servidor**, sin palabras clave | 14% | 9 ms |
| **Modelo de decisión** (`gpt-6-luna`) | 95% | 326 ms |

La prueba del modelo hizo 219 solicitudes: los 206 casos con categoría y 13 de los 20 sin
coincidencia, antes de detenerse tras 10 derivaciones consecutivas al motor local. El resultado
incluye esas derivaciones y es anterior al manejo actual de casos sin coincidencia; no es una
medición del modelo aislado.

A la [tarifa publicada de Decisions de OpenAI](https://developers.openai.com/api/docs/guides/decisions)
de $0,10 por millón de tokens de entrada sin caché y sin cargo por salida, los 298.634 tokens de
entrada estimados (caracteres divididos por cuatro) costarían unos **$0,03 por la prueba**, o
**$0,14 por cada 1.000 solicitudes similares**. No es un total facturado; excluye escrituras de
caché y recargos regionales.

## Instancia

Solo root puede abrir **Configuración → Instancia**:

- **Dirección de TKT** es la única dirección pública HTTP o HTTPS usada por los enlaces de
  notificación, la recuperación de contraseñas y los retornos del inicio de sesión de la empresa.
  Admite rutas de instalación, como `https://tkt.example.com/help`; no pegues una URL de retorno
  del proveedor. Los cambios quedan auditados. Desactiva el correo y los proveedores antes de borrarla.
- **Idioma de la interfaz** elige inglés o español como idioma predeterminado. Se conserva el
  idioma existente. Las elecciones personales en **Preferencias** tienen prioridad y no cambian.
  La antigua página Idioma redirige aquí; su endpoint de guardado ya no acepta cambios.
- **Acerca de** muestra la versión de tkt o, si está disponible, la revisión del código fuente.
  Un archivo fuente sin metadatos muestra `dev`. Es de solo lectura, no un ajuste de la base.

Al actualizar, si las dos direcciones guardadas difieren, prevalece la del correo. Un aviso
visible conserva la anterior dirección del inicio de sesión de la empresa para revisar los
registros de los proveedores. Si había una sola dirección o ambas eran iguales, se conserva.

### Inicio de sesión de la empresa

Configura Google Workspace y Microsoft Entra en **Configuración → Seguridad**. Los
administradores gestionan los proveedores, pero allí la dirección pública es de solo lectura:
solo root la cambia en Instancia. Copia cada URL de retorno en la consola del proveedor.
Al cambiar la dirección de Instancia cambian esos retornos; actualiza ambos registros antes
de depender del inicio de sesión de la empresa.

MCP todavía no está incluido en esta base (#493). Su integración posterior leerá la misma
dirección de Instancia, sin agregar otro campo de dirección ni mover los interruptores de API.

## Notificaciones por email

Solo root configura el email, en **Configuración → Notificaciones por email**: servidor, puerto
(25 cuando está vacío), cifrado, credenciales y remitente. Sin esa configuración la campana de
notificaciones sigue funcionando; el email agrega una copia de las mismas notificaciones.

| Campo | Por defecto | Efecto |
| --- | --- | --- |
| **Cifrado** | ninguno | STARTTLS o TLS es obligatorio en cuanto hay usuario y contraseña, porque las credenciales nunca se envían sin cifrar. |
| **Usuario** y **Contraseña** | vacíos | Opcionales si el servidor acepta correo sin autenticación. La contraseña guardada no se vuelve a mostrar; dejá el campo vacío para conservarla. |
| **No verificar el certificado** | desactivado | Mantiene la conexión cifrada pero deja de comprobar con quién se habla. |
| **Dirección del remitente** y **Nombre del remitente** | vacíos | El remitente que ven los destinatarios; el nombre es opcional. |
| **Dirección de TKT** | vacía | Solo lectura aquí; root la configura en **Configuración → Instancia** antes de activar el correo. Ver [Despliegue](deployment.md#la-url-base-pública). |

**Enviar email de prueba** manda un mensaje a la cuenta root con sesión iniciada usando la
configuración guardada. Un proceso en segundo plano entrega las notificaciones cada 15 segundos.

Cada persona puede desactivar el email en **Preferencias**. La contraseña SMTP se sella con el
archivo de clave que cubre [Backup y actualizacion](backup-and-upgrade.md#qué-backupear).

## Seguridad

**Configuración → Seguridad** guarda la política de contraseñas.

| Ajuste | Por defecto | Efecto |
| --- | --- | --- |
| **Longitud mínima de la contraseña** | 12, entre 8 y 64 | Solo contraseñas nuevas. |
| **Permite que cada persona cambie su propia contraseña desde Preferencias** | activado | Desactivado oculta la sección de contraseña salvo en las rutas que usa la administración. |
| **Ofrece «¿Olvidaste tu contraseña?» en la página de inicio de sesión** | activado | Agrega el enlace a la página de inicio de sesión. Sirve una sola vez, vence en una hora, guarda la contraseña nueva y cierra todas las sesiones de la cuenta. Se admite una solicitud por cuenta cada cinco minutos. |

La recuperación responde el mismo mensaje neutro, tenga o no la dirección una cuenta activa.

> [!NOTE]
> La recuperación de contraseña necesita esta opción y el email funcionando.

**Limitación conocida:** el límite de solicitudes y el enlace de un solo uso se aplican por
solicitud, no como un paso atómico entre dos solicitudes. Dos solicitudes para la misma cuenta
casi al mismo tiempo pueden enviar ambos emails, y el enlace de la más nueva invalida el anterior.
Solo funciona el enlace más reciente.

## Acceso a la API

**Configuración → API** administra las identidades y claves que usan otros sistemas. La
[referencia de la API v1](api.md) describe la autenticación, los endpoints y sus ejemplos.

- **El interruptor de la API** está apagado por defecto. Solo root lo enciende o lo apaga;
  mientras está apagado, se rechaza toda clave. Los administradores ven su estado.
- **Los usuarios de servicio** son las identidades con las que actúa una clave, así que todo
  cambio hecho por la API queda registrado a nombre de un usuario de servicio y nunca de una
  persona. Un usuario de servicio solo tiene el rol **Usuario** o **Agente**. Nunca inicia
  sesión, no recibe notificaciones, no se lo puede mencionar y no aparece en **Usuarios** ni en
  ningún selector de asignación o de mesas.
- **Las claves** pertenecen a un usuario de servicio, que puede tener varias para rotar una
  clave sin cortes. Cada clave tiene un nombre, uno o más alcances y un vencimiento opcional
  (deja de funcionar al comienzo de ese día, UTC). El token se muestra una sola vez, apenas se
  crea, y tkt solo guarda un hash. Copialo en ese momento; si se pierde, se reemplaza con una
  clave nueva.

| Alcance | Permite |
| --- | --- |
| `catalog:read` | Leer categorías y sus formularios. |
| `tickets:read` | Leer y buscar los tickets que el usuario de servicio puede ver. |
| `tickets:write` | Crear y actualizar tickets. |
| `comments:write` | Escribir comentarios públicos. |
| `comments:internal` | Escribir comentarios internos. Solo usuarios de servicio agentes. |
| `tickets:all` | Acceder a toda la cola para lecturas y escrituras. Solo usuarios de servicio agentes; siguen siendo necesarios los alcances del endpoint. |

> [!WARNING]
> Una clave filtrada con `tickets:all` y los alcances de escritura correspondientes puede
> cambiar cualquier ticket. El acceso a toda la cola solo debe otorgarse si la integración lo necesita.

Una clave nunca puede hacer más de lo que permite el rol de su usuario de servicio: un usuario de
servicio **Usuario** solo ve y crea sus propios tickets, tenga los alcances que tenga su clave.

**Revocar** detiene una clave en el acto. **Desactivar** un usuario de servicio revoca todas sus
claves; reactivarlo no las recupera. Crear y desactivar usuarios de servicio, crear y revocar
claves, y encender o apagar la API queda registrado con la persona que lo hizo.

## Clientes MCP

Asistentes de IA como Claude, Claude Code, VS Code y Cursor se conectan en `<URL pública>/mcp`
y actúan en nombre de la persona que los autoriza. La guía del [servidor MCP](mcp.md) describe
cómo conectar clientes, las herramientas y los errores.

- **El interruptor de MCP** está en **Configuración → API**, apagado por defecto e independiente
  del de la API. Solo root lo enciende o lo apaga; los administradores ven su estado. Encenderlo
  o apagarlo queda registrado con la persona que lo hizo.
- **La URL pública** es obligatoria antes: la **Dirección de TKT** en **Configuración →
  Notificaciones por email**. Cambiarla después desconecta a todos los clientes.
- **Mientras está apagado**, `/mcp`, `/oauth/*` y `/.well-known/oauth-*` responden 404 y los
  tokens existentes dejan de funcionar. Las autorizaciones se conservan y vuelven a funcionar al
  encenderlo de nuevo.
- **Un proxy inverso** tiene que reenviar esas rutas a tkt; ver
  [Habilitar MCP](mcp.md#habilitar-mcp).
- **Las conexiones pertenecen a las personas.** Cada persona revisa y revoca las suyas en
  **Preferencias → Aplicaciones conectadas**; no hay una vista con las conexiones de todos.
  **Desactivar** a una persona revoca todas sus conexiones.
- **El acceso es rol ∩ alcances.** Una conexión nunca puede hacer más que el rol de su persona,
  nunca recibe `tickets:all` sobre toda la cola y no llega a nada administrativo.

## Próximos pasos

- [Backupear la base de datos y el archivo de clave](backup-and-upgrade.md)
- [Recorrer el recorrido del solicitante y del agente](user-guide.md)
