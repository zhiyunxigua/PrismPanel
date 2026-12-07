plugins {
    id("com.gradleup.shadow")
}

dependencies {
    implementation(project(":core"))
    // 用 Maven Central 上的正式版 API：代码只依赖 net.md_5.bungee.api.*，
    // 而 bungeecord-proxy 的 SNAPSHOT 已经不在旧仓库里了。
    compileOnly("net.md-5:bungeecord-api:1.21-R0.3")
}

tasks.processResources {
    filesMatching("bungee.yml") {
        expand("version" to project.version)
    }
}

tasks.named<com.github.jengelman.gradle.plugins.shadow.tasks.ShadowJar>("shadowJar") {
    archiveFileName.set("Prism-Bungee.jar")
    relocate("com.google.gson", "com.xigua.prism.libs.gson")
}

tasks.build {
    dependsOn(tasks.shadowJar)
}
