# GoUpdateCore

Idiomas: [English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. Introducción

GoUpdateCore v1.1.0 es un núcleo de actualización y descarga en un único ejecutable para seis plataformas: Windows, Linux y macOS en x64 y ARM64. Comprueba versiones, puede comprobar y descargar actualizaciones automáticamente según la configuración y también descarga recursos generales. Admite conexiones HTTP Range concurrentes, reanudación mediante ETag, SHA-256 del archivo completo y verificación opcional de manifiestos firmados con Ed25519. La aplicación anfitriona puede usar la CLI o IPC con JSON Lines v3 y recibe la ruta del archivo verificado y el resultado. La decisión posterior corresponde a la aplicación: el núcleo no instala, eleva privilegios ni ejecuta archivos descargados.

La versión 1.1.0 amplía el núcleo con un vigilante de latidos (heartbeat) que cancela el trabajo cuando se pierde la aplicación anfitriona, diagnósticos CSV estructurados con un presupuesto global de almacenamiento, un contrato estable de códigos de error, comparación de versiones tolerante, transparencia de las notas de GitHub Release y detección automática de archivos `.sha256` acompañantes. Todas las compilaciones son Go puro con `CGO_ENABLED=0` y cero módulos de terceros.

<p align="center"><img src="assets/readme/update-flow.svg" alt="Comprobar, descargar y verificar antes de devolver la ruta del archivo" width="100%"></p>

## 2. Descarga e integración

Descargue los paquetes de plataforma desde la página de GitHub Releases. Cada paquete contiene un ejecutable independiente y la licencia Zlib; las sumas SHA-256 se ofrecen por paquete y en un archivo conjunto `SHA256SUMS.txt`:

~~~text
GoUpdateCore-v1.1.0-windows-amd64.zip   GoUpdateCore-v1.1.0-windows-arm64.zip
GoUpdateCore-v1.1.0-linux-amd64.tar.gz  GoUpdateCore-v1.1.0-linux-arm64.tar.gz
GoUpdateCore-v1.1.0-darwin-amd64.tar.gz GoUpdateCore-v1.1.0-darwin-arm64.tar.gz
~~~

Para compilar desde el código fuente con la versión de Go indicada en go.mod:

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

En Linux o macOS use `sh scripts/build.sh`. Ambos puntos de entrada compilan los seis destinos con `CGO_ENABLED=0`, `-trimpath` y `-ldflags="-s -w"`; consulte [BUILD](docs/BUILD.md) para compilar un solo destino y las opciones de salida.

La aplicación puede invocar comandos CLI o iniciar el servicio IPC con JSON Lines v3:

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

La aplicación decide el flujo de actualización; el núcleo devuelve resultados de comprobación, descarga y verificación. Consulta la [guía de integración](docs/INTEGRATION.md) y el [protocolo IPC](docs/IPC_PROTOCOL.md), ambos en inglés, para los mensajes y el ciclo de vida.

## 3. Configuración y actualizaciones

### 3.1 Inicialización y validación

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" init
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" validate
~~~

El directorio de datos aísla los archivos de ejecución. Si se omite el parámetro, se usa el directorio de configuración del usuario actual. init crea los ajustes que falten sin sobrescribir archivos existentes. La configuración del esquema 3 separa responsabilidades en dos archivos: `data/userdata.json` guarda el recurso y las preferencias del usuario; `data/coredata.json` define la política de actualización, los límites de descarga, seguridad, proxy, registro y limpieza. Los archivos del esquema 2 anterior se rechazan; no hay importador. El parámetro opcional `--host-pid` permite a las ejecuciones IPC supervisar el proceso anfitrión.

### 3.2 Comprobación de versiones

Configura la versión actual y una fuente para la última versión: valor manual, JSON/TXT local o remoto, o etiqueta de GitHub Release. check compara versiones con orden decimal tolerante por segmentos — hasta 64 segmentos, ceros a la izquierda sin importancia, precedencia Alpha/Beta/RC y resultado `unknown` para etiquetas no reconocidas — e informa `up_to_date`, `update_available`, `ahead`, `unknown` o `check_failed`.

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" check
~~~

### 3.3 Comportamiento automático

La sección update de coredata.json controla el inicio:

| auto_check | auto_download | Comportamiento |
| --- | --- | --- |
| false | false | Sin comprobación inicial ni descarga automática; funcionan los comandos manuales. |
| false | true | Sin comprobación inicial, tampoco se activa una descarga al iniciar; funcionan los comandos manuales. |
| true | false | Comprueba al iniciar; la aplicación decide si descargar. |
| true | true | Comprueba al iniciar y descarga si encuentra una actualización. |

Los valores predeterminados son auto_check=true y auto_download=false. Desactivar auto_check no impide usar check manualmente; desactivar auto_download no impide ejecutar download explícitamente. La descarga nunca instala ni ejecuta el archivo. El esquema completo está en la [configuración](docs/CONFIGURATION.md), en inglés.

## 4. Uso como motor de descargas

Al desactivar la comprobación inicial, el mismo ejecutable sirve como núcleo de descargas generales. Este es un fragmento de coredata.json, no el archivo completo:

~~~json
{"update":{"auto_check":false,"auto_download":false}}
~~~

Pasa una URL directamente; example.com es un marcador de posición, no una dirección de descarga del proyecto:

~~~powershell
.\GoUpdateCore.exe download --url "https://example.com/file.zip" --threads 12
~~~

El parámetro threads solicita conexiones HTTP para un archivo, no hilos del sistema operativo ni tareas simultáneas. El valor predeterminado es 4; el máximo configurado es 32 por defecto y puede aumentarse hasta 64. Se admiten enteros de 1 al máximo configurado. Más conexiones no garantizan más velocidad. Los fragmentos Range se reanudan según la identidad del recurso y ETag; si el servidor no admite Range o se desconoce la longitud, se usa una conexión. Los archivos pequeños también pueden usar menos. Las extensiones de los archivos descargados no tienen restricciones; solo se aplica seguridad de rutas. El archivo completo se comprueba con SHA-256 contra un resumen esperado de confianza, o con `auto_sha256` contra un archivo `.sha256` detectado. Se comprueba el espacio libre en disco antes de iniciar la transferencia. Cada raíz de datos permite una sola tarea activa. La aplicación recibe la ruta del archivo y el resultado de verificación.

## 5. Documentación adicional

- [Configuración](docs/CONFIGURATION.md) — esquema 3, fuentes de versiones, seguridad, proxy y migración.
- [Protocolo IPC](docs/IPC_PROTOCOL.md) — solicitudes, eventos JSON Lines v3 y el vigilante de latidos.
- [Integración](docs/INTEGRATION.md) — ciclo de vida y ejemplos de CLI.
- [Archivos de ejecución](docs/RUNTIME_FILE_INVENTORY.md) — datos y limpieza.
- [Compilación](docs/BUILD.md) — scripts, destinos y verificación.
- [Plataformas](docs/PLATFORMS.md) — estado de soporte y nivel de validación por destino.
- [Especificación de registro](docs/LOGGING_SPEC.md) — esquema CSV 1, rotación y retención.
- [Códigos de error](docs/ERROR_CODES.md) — contrato de errores y códigos de salida.
- [Especificaciones legibles por máquina](docs/spec/) — definiciones JSON de errores y campos de registro.
- [Matriz de compatibilidad](docs/FEATURE_COMPATIBILITY_MATRIX.md) — funciones admitidas por versión del motor.
- [Análisis del núcleo Python](docs/PYTHON_CORE_ANALYSIS.md) — comparación de diseño con el núcleo Python original.
- [Notas de diseño históricas](docs/history/) — comparación temprana con Python; no es la especificación actual.

Distribuido bajo la [Licencia Zlib](LICENSE).
