import org.gradle.api.Project
import org.gradle.api.file.Directory
import org.gradle.api.provider.Provider
import org.gradle.api.tasks.Exec
import org.gradle.kotlin.dsl.register

/**
 * The project's version: the Gradle property scr01.version (the release workflow passes
 * the tag's, 0.2.0-beta.1), else the repository's VERSION file.
 */
fun Project.scr01Version(): String =
    providers.gradleProperty("scr01.version").orNull
        ?: rootDir.resolve("../VERSION").readText().trim()

/**
 * A version's code, which must rise with every release, pre-releases before their release
 * (as inaba's): ((major * 100 + minor) * 100 + patch) * 1000 + stage * 100 + n, the stage
 * dev 0, alpha 1, beta 2, rc 3, the release 9 (n 0). 0.1.0 is 100900, 0.2.0-beta.1 is
 * 200201. Minor, patch and n up to 99.
 */
fun versionCodeOf(version: String): Int {
    val m = Regex("""(\d+)\.(\d+)\.(\d+)(?:-(dev|alpha|beta|rc)\.(\d+))?""").matchEntire(version)
        ?: error("version $version is not major.minor.patch, with -alpha.N, -beta.N or -rc.N")
    val (major, minor, patch) = (1..3).map { m.groupValues[it].toInt() }
    val n = m.groupValues[5].toIntOrNull() ?: 0
    require(minor < 100 && patch < 100 && n < 100) { "version $version has a part past 99" }
    val stage = when (m.groupValues[4]) { "dev" -> 0; "alpha" -> 1; "beta" -> 2; "rc" -> 3; else -> 9 }
    return ((major * 100 + minor) * 100 + patch) * 1000 + stage * 100 + n
}

/** Android's ABIs: Go's GOARCH and the NDK's clang for each. */
private val goTargets = mapOf(
    "arm64-v8a" to ("arm64" to "aarch64-linux-android"),
    "armeabi-v7a" to ("arm" to "armv7a-linux-androideabi"),
    "x86_64" to ("amd64" to "x86_64-linux-android"),
    "x86" to ("386" to "i686-linux-android"),
)

/**
 * Builds libscr01tray.so (the repository's cmd/libscr01tray) for each ABI, with the app's
 * build tags, before the app builds, and answers the directory to add to its jniLibs.
 * Each app chooses its tags: the companion serves (companion, terminal, root), a client
 * calls (client). Go comes from PATH, or the Gradle property scr01.go.
 */
fun Project.libscr01tray(
    tags: List<String>,
    abis: List<String>,
    minSdk: Int,
    ndkDirectory: Provider<Directory>,
): Provider<Directory> {
    val repository = rootDir.resolve("..")
    val out = layout.buildDirectory.dir("libscr01tray")
    val version = scr01Version()
    val ndkHost = System.getProperty("os.name").lowercase().let {
        when {
            it.startsWith("mac") -> "darwin-x86_64"
            it.startsWith("windows") -> "windows-x86_64"
            else -> "linux-x86_64"
        }
    }
    val builds = abis.map { abi ->
        val (goarch, clang) = goTargets[abi] ?: error("no Go target for $abi")
        tasks.register<Exec>("libscr01tray-$abi") {
            inputs.files(fileTree(repository) {
                include("cmd/**/*.go", "cmd/**/*.h", "internal/**/*.go", "proto/**/*.go", "go.mod", "go.sum")
                exclude("**/*_test.go")
            })
            inputs.property("tags", tags)
            inputs.property("version", version)
            val so = out.map { it.file("$abi/libscr01tray.so") }
            outputs.file(so)
            workingDir = repository
            val cc = ndkDirectory.map { it.file("toolchains/llvm/prebuilt/$ndkHost/bin/$clang$minSdk-clang").asFile.path }
            doFirst { environment("CC", cc.get()) }
            environment("CGO_ENABLED", "1")
            environment("GOOS", "android")
            environment("GOARCH", goarch)
            if (goarch == "arm") environment("GOARM", "7")
            // Reproducible: no paths, no VCS stamp, no symbols; 16 KB pages, as Android 15 on asks.
            commandLine(
                providers.gradleProperty("scr01.go").getOrElse("go"), "build",
                "-tags", tags.joinToString(","), "-trimpath", "-buildvcs=false", "-buildmode=c-shared",
                "-ldflags=-s -w -X github.com/Alex4386/scr01tray/internal/buildinfo.Version=$version " +
                    "-extldflags=-Wl,-z,max-page-size=16384",
                "-o", so.get().asFile.path, "./cmd/libscr01tray",
            )
        }
    }
    tasks.named("preBuild") { dependsOn(builds) }
    return out
}

/**
 * Builds libscr01pty.so, the companion's root terminal and voice helper (cmd/scr01pty): an
 * executable, named as a library so Android extracts it executable with the app's
 * native libraries. Pure Go, no NDK. Into the same directory as libscr01tray.so.
 */
fun Project.scr01pty(abis: List<String>, out: Provider<Directory>) {
    val repository = rootDir.resolve("..")
    val builds = abis.map { abi ->
        val (goarch, _) = goTargets[abi] ?: error("no Go target for $abi")
        tasks.register<Exec>("scr01pty-$abi") {
            inputs.files(fileTree(repository) {
                include(
                    "cmd/scr01pty/**/*.go", "internal/ptyrelay/**/*.go", "internal/rtprelay/**/*.go",
                    "internal/voice/**/*.go", "go.mod", "go.sum",
                )
                exclude("**/*_test.go")
            })
            val binary = out.map { it.file("$abi/libscr01pty.so") }
            outputs.file(binary)
            workingDir = repository
            environment("CGO_ENABLED", "0")
            environment("GOOS", "android")
            environment("GOARCH", goarch)
            if (goarch == "arm") environment("GOARM", "7")
            commandLine(
                providers.gradleProperty("scr01.go").getOrElse("go"), "build",
                "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
                "-o", binary.get().asFile.path, "./cmd/scr01pty",
            )
        }
    }
    tasks.named("preBuild") { dependsOn(builds) }
}
