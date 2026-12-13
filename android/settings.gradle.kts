pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}
dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}
rootProject.name = "SCR01Tray"
// :core is shared: libscr01tray's JNI and the protobuf messages. Each app builds
// libscr01tray.so itself, with its own tags (buildSrc).
include(":core")
include(":companion")
