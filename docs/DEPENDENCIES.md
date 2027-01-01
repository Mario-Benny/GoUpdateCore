# Dependencies

GoUpdateCore uses golang.org/x/sys v0.46.0 with the module checksums recorded in go.sum. Linux uses unix.Renameat2 with RENAME_NOREPLACE plus Unix no-follow file opening. Darwin uses unix.RenamexNp with RENAME_EXCL plus Unix no-follow file opening, exposed by the Go project's syscall bindings for CGO-free builds. Windows uses x/sys/windows for reparse-point-safe file opening (`CreateFile` with `FILE_FLAG_OPEN_REPARSE_POINT`, `GetFileInformationByHandle` and `GetFileType`) in addition to standard-library system calls.

GoUpdateCore uses the Zlib License. The dependency retains its own BSD-3-Clause license. The build driver includes the upstream license as x-sys-LICENSE.txt in every platform package.

## Upstream license text

~~~text
Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
~~~
