package me.alex4386.utils.scr01tray.core

import me.alex4386.utils.scr01tray.proto.AndroidStatus
import me.alex4386.utils.scr01tray.proto.Battery
import me.alex4386.utils.scr01tray.proto.CellMetrics

/** An AndroidStatus as labelled lines, for any app's screen. Empty values are left out. */
object Readings {
    data class Line(val label: Label, val value: String)

    enum class Label { NETWORK, SIGNAL, CELL, BATTERY, SIM }

    fun lines(status: AndroidStatus): List<Line> {
        val lines = mutableListOf<Line>()
        if (status.hasRadio()) {
            val radio = status.radio
            var network = radio.dataTechnology
            if (radio.fiveG) network = "5G ($network)"
            if (radio.hasCarrierAggregation() && radio.carrierAggregation) network += ", carrier aggregation"
            if (radio.hasInService() && !radio.inService) network = "No service"
            lines += Line(Label.NETWORK, network)

            val signal = listOfNotNull(
                if (radio.hasNr()) cell("NR", radio.nr) else null,
                if (radio.hasLte()) cell("LTE", radio.lte) else null,
            )
            lines += Line(Label.SIGNAL, signal.joinToString("\n"))

            val cell = listOfNotNull(
                if (radio.hasChannelNumber()) "Channel ${radio.channelNumber}" else null,
                radio.bandwidthsMhzList.takeIf { it.isNotEmpty() }
                    ?.joinToString(" + ", postfix = " MHz") { "%g".format(it) },
            )
            lines += Line(Label.CELL, cell.joinToString(", "))
        }
        if (status.hasBattery() && status.battery.hasLevel()) {
            val battery = status.battery
            var text = "${battery.level}%"
            if (battery.hasTemperatureC()) text += ", %.1f °C".format(battery.temperatureC)
            when (battery.charge) {
                Battery.Charge.CHARGE_CHARGING -> text += ", charging"
                Battery.Charge.CHARGE_FULL -> text += ", full"
                else -> Unit
            }
            lines += Line(Label.BATTERY, text)
        }
        if (status.hasTelephony()) {
            val telephony = status.telephony
            lines += Line(
                Label.SIM,
                listOf(telephony.simState, telephony.operatorName).filter { it.isNotEmpty() }.joinToString(", "),
            )
        }
        return lines.filter { it.value.isNotEmpty() }
    }

    private fun cell(name: String, metrics: CellMetrics): String? {
        if (!metrics.hasRsrp()) return null
        var line = "$name RSRP ${metrics.rsrp} dBm"
        if (metrics.hasRsrq()) line += ", RSRQ ${metrics.rsrq} dB"
        if (metrics.hasSinr()) line += ", SINR ${metrics.sinr} dB"
        return line
    }
}
