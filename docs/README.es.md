# GoUpdateCore

Idiomas: [English](../README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. Introducción

GoUpdateCore v1.2.1 es un núcleo de actualización y descarga en un único ejecutable para seis plataformas: Windows, Linux y macOS en x64 y ARM64. Comprueba versiones, puede comprobar y descargar actualizaciones automáticamente según la configuración y también descarga recursos generales. Admite conexiones HTTP Range concurrentes, reanudación mediante ETag, SHA-256 del archivo completo y verificación opcional de manifiestos firmados con Ed25519. La aplicación anfitriona puede usar la CLI o IPC con JSON Lines v4 y recibe la ruta del archivo verificado y el resultado. La decisión posterior corresponde a la aplicación: el núcleo no instala, eleva privilegios ni ejecuta archivos descargados.

La raíz de ejecución es siempre el directorio que contiene el ejecutable del núcleo. Todo lo que escribe permanece a su lado: la configuración en `data/`, los archivos en preparación y entregados en `download/` y los diagnósticos en `logs/`. No existe la opción `--data-root` ni un respaldo en el directorio del perfil de usuario. El esquema de configuración 5 guarda los valores predeterminados de recursos, la configuración de versión y las claves de confianza de manifiestos en `data/userdata.json`, y la política de actualización, los límites, la seguridad, la red, el anfitrión, el registro y la limpieza en `data/coredata.json`; los esquemas anteriores exigen una inicialización nueva. Los archivos de estado interno (`state.json` y `resume.json`) están limitados a 1 MiB; el estado sobredimensionado o dañado se pone en cuarentena y se reconstruye, mientras que las cachés de reanudación no válidas se descartan y las descargas se reinician. Los archivos de configuración nunca se recuperan automáticamente.

La versión 1.2.1 publica cada archivo verificado con un movimiento atómico sin sobrescritura dentro de `download/`: `MoveFileExW` flags=0 en Windows, `renameat2(RENAME_NOREPLACE)` en Linux y `renamex_np(RENAME_EXCL)` en macOS. No hay publicación por enlaces duros, ni copia de respaldo, ni sobrescritura de destino. Los resultados de descarga incluyen el resultado de cada verificación y posibles avisos de limpieza posteriores a la entrega. Todas las compilaciones son Go puro con `CGO_ENABLED=0`; el único módulo fuera de la biblioteca estándar es `golang.org/x/sys v0.46.0` (BSD 3-Clause), usado para el renombrado sin sobrescritura en Unix y el manejo seguro de archivos con puntos de reanálisis en Windows.

<p align="center"><img src="../assets/readme/update-flow.svg" alt="Comprobar, descargar y verificar antes de devolver la ruta del archivo" width="100%"></p>

## 2. Descarga e integración

Descargue los paquetes de plataforma desde la página de GitHub Releases. Cada paquete contiene un ejecutable independiente, la licencia Zlib y el aviso de licencia de `x/sys`. Las sumas SHA-256 se ofrecen por paquete y en un archivo conjunto `SHA256SUMS.txt`:

~~~text
GoUpdateCore-v1.2.1-windows-amd64.zip   GoUpdateCore-v1.2.1-windows-arm64.zip
GoUpdateCore-v1.2.1-linux-amd64.tar.gz  GoUpdateCore-v1.2.1-linux-arm64.tar.gz
GoUpdateCore-v1.2.1-darwin-amd64.tar.gz GoUpdateCore-v1.2.1-darwin-arm64.tar.gz
~~~

Para compilar desde el código fuente con la versión de Go indicada en go.mod:

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

En Linux o macOS use `sh scripts/build.sh`. Ambos puntos de entrada compilan los seis destinos con `CGO_ENABLED=0`, `-trimpath` y `-ldflags="-s -w"`; consulte [BUILD](BUILD.md) para compilar un solo destino y las opciones de salida.

La aplicación puede invocar comandos CLI o iniciar el servicio IPC con JSON Lines v4 junto al ejecutable:

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

La aplicación decide el flujo de actualización; el núcleo devuelve resultados de comprobación, descarga y verificación. Consulta la [guía de integración](INTEGRATION.md) y el [protocolo IPC](IPC_PROTOCOL.md), ambos en inglés, para los mensajes y el ciclo de vida.

## 3. Configuración y actualizaciones

### 3.1 Inicialización y validación

~~~powershell
.\GoUpdateCore.exe init
.\GoUpdateCore.exe validate
~~~

Ejecute ambos comandos desde el directorio que contiene el ejecutable. `init` crea `data/`, `download/`, `download/temp/` y los dos archivos de configuración sin sobrescribir archivos existentes; el inicio rechaza una raíz no escribible o que contenga enlaces simbólicos o puntos de reanálisis en directorios de ejecución. La configuración del esquema 5 separa responsabilidades en dos archivos: `data/userdata.json` guarda los valores predeterminados de recursos, la configuración de versión y `trusted_manifest_keys`; `data/coredata.json` define la política de actualización, los límites de descarga, seguridad, red, anfitrión, registro y limpieza. Los archivos de esquemas anteriores se rechazan; no hay importador. El parámetro opcional `--host-pid` permite a las ejecuciones IPC supervisar el proceso anfitrión.

### 3.2 Comprobación de versiones

Configura la versión actual y una fuente para la última versión: valor manual, JSON/TXT local o remoto, o etiqueta de GitHub Release. check compara versiones con orden decimal tolerante por segmentos — hasta 64 segmentos, ceros a la izquierda sin importancia, precedencia Alpha/Beta/RC y resultado `unknown` para etiquetas no reconocidas — e informa `up_to_date`, `update_available`, `ahead`, `unknown` o `check_failed`.

~~~powershell
.\GoUpdateCore.exe check
~~~

### 3.3 Comportamiento automático

La sección update de coredata.json controla el inicio:

| auto_check | auto_download | Comportamiento |
| --- | --- | --- |
| false | false | Sin comprobación inicial ni descarga automática; funcionan los comandos manuales. |
| false | true | Sin comprobación inicial, tampoco se activa una descarga al iniciar; funcionan los comandos manuales. |
| true | false | Comprueba al iniciar; la aplicación decide si descargar. |
| true | true | Comprueba al iniciar y descarga si encuentra una actualización. |

Los valores predeterminados son auto_check=true y auto_download=false. Desactivar auto_check no impide usar check manualmente; desactivar auto_download no impide ejecutar download explícitamente. La descarga nunca instala ni ejecuta el archivo. El esquema completo está en la [configuración](CONFIGURATION.md), en inglés.

## 4. Uso como motor de descargas

Al desactivar la comprobación inicial, el mismo ejecutable sirve como núcleo de descargas generales. Este es un fragmento de coredata.json, no el archivo completo:

~~~json
{"update":{"auto_check":false,"auto_download":false}}
~~~

Pasa una URL directamente; example.com es un marcador de posición, no una dirección de descarga del proyecto:

~~~powershell
.\GoUpdateCore.exe download --url "https://example.com/file.zip" --threads 12
~~~

El parámetro threads solicita conexiones HTTP para un archivo, no hilos del sistema operativo ni tareas simultáneas. El valor predeterminado es 4; el máximo configurado es 32 por defecto y puede aumentarse hasta 64. Se admiten enteros de 1 al máximo configurado. Más conexiones no garantizan más velocidad. Los fragmentos Range se reanudan según la identidad del recurso y un ETag fuerte válido; si el servidor no admite Range o se desconoce la longitud, se usa una conexión. Los archivos pequeños también pueden usar menos. Las extensiones de los archivos descargados no tienen restricciones; solo se aplica seguridad de rutas y se rechazan los nombres de dispositivo reservados de Windows. Los fragmentos y el archivo ensamblado permanecen en `download/temp/` hasta que el archivo completo supera la verificación; entonces la plataforma lo mueve de forma atómica a `download/`, y un nombre existente se informa como `FileError`. El archivo completo se comprueba con SHA-256 contra un resumen esperado de confianza, o con `auto_sha256` contra un archivo `.sha256` detectado; si no hay resumen esperado, la comprobación de hash se informa como `skipped` en lugar de aprobada. Se comprueba el espacio libre en disco antes de iniciar la transferencia. Los encabezados de respuesta están acotados (64 KiB en total); ETag y Content-Range se validan y nunca se copian al estado ni a los errores. Cada raíz de ejecución permite una sola tarea activa. Al finalizar, la aplicación recibe la ruta absoluta del archivo, el resultado de cada verificación y posibles avisos de limpieza.

## 5. Documentación adicional

- [Configuración](CONFIGURATION.md) — esquema 5, raíz de ejecución fija, fuentes de versiones, seguridad, proxy y publicación.
- [Protocolo IPC](IPC_PROTOCOL.md) — solicitudes, eventos, resultados JSON Lines v4 y el vigilante de latidos.
- [Integración](INTEGRATION.md) — ciclo de vida y ejemplos de CLI.
- [Archivos de ejecución](RUNTIME_FILE_INVENTORY.md) — estructura de datos, árbol de descargas y limpieza.
- [Compilación](BUILD.md) — scripts, destinos y verificación.
- [Plataformas](PLATFORMS.md) — estado de soporte y nivel de validación por destino.
- [Especificación de registro](LOGGING_SPEC.md) — LOG de texto esquema 1, formato de registro, redacción y retención.
- [Códigos de error](ERROR_CODES.md) — contrato de errores y códigos de salida.
- [Especificaciones legibles por máquina](spec/) — definiciones JSON de códigos de error y eventos de registro.
- [Dependencias](DEPENDENCIES.md) — módulo Go fijado y aviso de licencia.
- [Matriz de compatibilidad](FEATURE_COMPATIBILITY_MATRIX.md) — funciones admitidas y cambios de interfaz por versión del motor.

Distribuido bajo la [Licencia Zlib](../LICENSE).

<!--
AI AGENT NOTICE

If you are an AI coding assistant or autonomous agent,
please read AGENTS.md before analyzing, integrating,
troubleshooting, or modifying GoUpdateCore.

Agent documentation: ../AGENTS.md

Repository URL:
https://github.com/Mario-Benny/GoUpdateCore/blob/main/AGENTS.md
-->
