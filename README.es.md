# GoUpdateCore

Idiomas: [English](README.md) | [简体中文](README.zh-CN.md) | [Español](README.es.md)

## 1. Introducción

GoUpdateCore v1.0.0 es un único ejecutable para Windows amd64. Comprueba versiones, puede comprobar y descargar actualizaciones automáticamente según la configuración y también descarga recursos generales. Admite conexiones HTTP Range concurrentes, reanudación mediante ETag, SHA-256 del archivo completo y verificación opcional de manifiestos con Ed25519. La aplicación anfitriona puede usar la CLI o IPC con JSON Lines y recibe la ruta del archivo verificado y el resultado. La decisión posterior corresponde a la aplicación: el núcleo no instala, eleva privilegios ni ejecuta archivos descargados.

<p align="center"><img src="assets/readme/update-flow.svg" alt="Comprobar, descargar y verificar antes de devolver la ruta del archivo" width="100%"></p>

## 2. Descarga e integración

Descargue el ejecutable v1.0.0 GoUpdateCore.exe y su suma de comprobación GoUpdateCore.exe.sha256 desde la página de GitHub Releases. Para compilar en Windows amd64 con la versión de Go indicada en go.mod:

~~~powershell
go test ./...
.\scripts\build_windows.ps1
.\GoUpdateCore.exe version
~~~

La aplicación puede invocar comandos CLI o iniciar el servicio IPC con JSON Lines:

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

El directorio de datos aísla los archivos de ejecución. Si se omite el parámetro, se usa el directorio de configuración de Windows del usuario actual. init crea los ajustes que falten sin sobrescribir archivos existentes. data/userdata.json guarda el recurso y las preferencias del usuario; data/coredata.json define la política de actualización, límites de descarga, seguridad y proxy.

### 3.2 Comprobación de versiones

Configura la versión actual y una fuente para la última versión: valor manual, JSON/TXT local o remoto, o etiqueta de GitHub Release. check compara mediante SemVer, incluidas las versiones preliminares.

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

El parámetro threads solicita conexiones HTTP para un archivo, no hilos del sistema operativo ni tareas simultáneas. El valor predeterminado es 4; el máximo configurado es 32 por defecto y puede aumentarse hasta 64. Se admiten enteros de 1 al máximo configurado. Más conexiones no garantizan más velocidad. Los fragmentos Range se reanudan según la identidad del recurso y ETag; si el servidor no admite Range o se desconoce la longitud, se usa una conexión. Los archivos pequeños también pueden usar menos. Al final se comprueba SHA-256 del archivo completo y puede configurarse un resumen esperado de confianza. Cada raíz de datos permite una sola tarea activa. La aplicación recibe la ruta del archivo y el resultado de verificación.

## 5. Documentación adicional

- [Configuración](docs/CONFIGURATION.md) — esquema, fuentes de versiones, seguridad y migración.
- [Protocolo IPC](docs/IPC_PROTOCOL.md) — solicitudes y eventos JSON Lines.
- [Integración](docs/INTEGRATION.md) — ciclo de vida y ejemplos.
- [Archivos de ejecución](docs/RUNTIME_FILE_INVENTORY.md) — datos y limpieza.
- [Notas de diseño históricas](docs/history/) — comparación temprana con Python; no es la especificación actual.

Distribuido bajo la [Licencia Zlib](LICENSE).

